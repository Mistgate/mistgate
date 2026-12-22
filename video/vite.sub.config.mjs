// The person's page beside the admin (`loops.mjs link` needs both at once): two Vite servers of one web/ folder must not share
// the cache of the bundled dependencies, or each breaks the other's modules. From the repository root:
//   pnpm --dir web exec vite -c ../video/vite.sub.config.mjs --host 127.0.0.1 --port 5294 --strictPort
import base from "../web/vite.sub.config.ts";

export default { ...base, cacheDir: "node_modules/.vite-sub" };
