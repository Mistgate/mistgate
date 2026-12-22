import { waitUntil } from "cloudflare:workers";

// The other half of keepAlive (shell.ts). One Go program serves every request of an isolate: a goroutine of one request often
// starts its D1 read while another request's invocation is the one running (it was woken by that request releasing a lock),
// and Cloudflare cancels the I/O of an invocation that has ended. The read then never settles, and whatever lock it was
// started under stays taken. So the Go side hands each promise it starts to this hook (edge/d1driver: Keep), and the
// invocation running at that moment stays until the promise settles (waitUntil: up to 30 s after the response).
// The entry scripts import this for its effect.
(globalThis as { mgKeepAlive?: (work: Promise<unknown>) => void }).mgKeepAlive = (work) => waitUntil(work.then(() => {}, () => {}));
