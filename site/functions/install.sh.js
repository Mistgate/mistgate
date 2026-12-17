import { installRow, record } from "../stats/lib.js";

// The file is served by the static assets as before; only a 200 is counted, and a failure of the count is swallowed.
export async function onRequestGet({ request, env, next, waitUntil }) {
  const response = await next();
  if (response.status === 200) waitUntil(Promise.resolve().then(() => record(env.DB, installRow(request, Date.now()))).catch(() => {}));
  return response;
}
