import { defineConfig } from "vite-plus";
import { jq79 } from "jq79/vite";
import { watchSources } from "./watch-sources.js";

export default defineConfig({
  // safeEval: components are precompiled so the UI runs under a CSP without
  // 'unsafe-eval' (see internal/web.ContentSecurityPolicy).
  plugins: [jq79({ safeEval: true }), watchSources],
  build: {
    // go:embed cannot reach outside its package, so the build lands there.
    outDir: "../internal/web/dist",
    emptyOutDir: true,
    // Two pages: the app, and /styleguide/ (static, no API calls).
    rolldownOptions: {
      input: { app: "index.html", styleguide: "styleguide/index.html" },
    },
  },
  test: {
    include: ["src/**/*.test.ts"],
    // tokens.test.ts reads tokens.css?raw; Vitest empties CSS unless told.
    css: { include: [/tokens\.css/] },
  },
});
