import base from "./vite.config";
const b = base as any;
export default { ...b, test: { ...b.test, setupFiles: ["./zz-midnight-setup.ts", ...b.test.setupFiles] } };
