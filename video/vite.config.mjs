// The admin and the person's page from one dev server, for loops.mjs. From the repository root:
//   pnpm --dir web exec vite -c ../video/vite.config.mjs --host 127.0.0.1 --port 5293 --strictPort
import admin from "../web/vite.config.ts";
import sub from "../web/vite.sub.config.ts";

export default { ...admin, plugins: [...admin.plugins, sub.plugins.find((p) => p.name === "mg-dev-data")] };
