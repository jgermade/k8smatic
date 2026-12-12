import { defineConfig } from "vite-plus";
import { jq79 } from "jq79/vite";

export default defineConfig({
  // safeEval: components are precompiled so the UI runs under a CSP without
  // 'unsafe-eval' (see internal/web.ContentSecurityPolicy).
  plugins: [jq79({ safeEval: true })],
  build: {
    // go:embed cannot reach outside its package, so the build lands there.
    outDir: "../internal/web/dist",
    emptyOutDir: true,
  },
  test: {
    include: ["src/**/*.test.ts"],
  },
});
