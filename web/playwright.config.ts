import { defineConfig, devices } from "@playwright/test";

// Run through scripts/e2e.sh (make e2e), which starts Mailpit and k8smatic ui and
// passes their addresses in E2E_* variables.
export default defineConfig({
  testDir: "e2e",
  // One k8smatic instance, one setup: the tests build on each other.
  workers: 1,
  fullyParallel: false,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? "github" : "list",
  timeout: 30_000,
  use: {
    baseURL: process.env.E2E_BASE,
    trace: "off",
    screenshot: "only-on-failure",
  },
  projects: [
    {
      // Chromium only: passkeys use its CDP virtual authenticator.
      name: "chromium",
      use: {
        ...devices["Desktop Chrome"],
        launchOptions: { executablePath: process.env.PW_CHROMIUM_PATH || undefined },
      },
    },
  ],
});
