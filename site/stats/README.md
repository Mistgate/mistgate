# Site statistics

The collector counts anonymous page views, GitHub link clicks and successful install script downloads, grouped by date and coarse dimensions. It also counts rejected beacons by reason. It stores no IP address, user agent string, full referrer, cookie or identifier.

The collector is two Pages Functions of the `mistgate-docs` project, because mistgate.app is served by Cloudflare Pages on a custom domain and a zone Worker route does not run in front of it:

- `functions/api/p.js`: `POST /api/p` writes one count to D1 and always answers 204.
- `functions/install.sh.js`: `GET /install.sh` serves the static file and counts it on status 200. A failed count never changes the answer.

Both import `stats/lib.js`, which holds the rules (`classify`, `installRow`, `parseSitemap`, `record`). `build.mjs` writes `_routes.json` with only `/api/p` and `/install.sh`, so no other request runs a Function. The D1 binding `DB` is declared in `wrangler.jsonc` (`pages_build_output_dir`); `wrangler pages deploy` reads it from the folder it is run in, as it does `functions/`. That file is then the source of truth for the project's bindings: a binding or variable set only in the dashboard may not be carried over by the next deploy, so move any into the file first.

Before deploying the admin Worker, put `admin.mistgate.app` behind a Cloudflare Access application that allows only the owner. The admin Worker is separate (`stats/admin.js`, `stats/wrangler.admin.jsonc`). From `site/`, run:

```sh
npx wrangler@4 d1 create mistgate-stats          # once; put its id in wrangler.jsonc and stats/wrangler.admin.jsonc
npx wrangler@4 d1 migrations apply mistgate-stats --remote
pnpm build:all
npx wrangler@4 pages deploy public --project-name mistgate-docs --branch main
npx wrangler@4 secret put ACCESS_TEAM -c stats/wrangler.admin.jsonc
npx wrangler@4 secret put ACCESS_AUD -c stats/wrangler.admin.jsonc
npx wrangler@4 secret put OWNER_EMAIL -c stats/wrangler.admin.jsonc
npx wrangler@4 deploy -c stats/wrangler.admin.jsonc
```

Check: `curl -s -o /dev/null -w "%{http_code}\n" -X POST https://mistgate.app/api/p -d '{}'` answers 204 (a rejected beacon is counted as a drop), and `npx wrangler@4 pages deployment tail --project-name mistgate-docs` shows invocations for `/api/p` and `/install.sh` only. Locally: `npx wrangler@4 d1 migrations apply mistgate-stats --local`, then `npx wrangler@4 pages dev`.