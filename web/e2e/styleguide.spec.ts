import { expect, test } from "@playwright/test";
import { expectClean, watchConsole } from "./helpers";

test("the styleguide renders under the CSP in both schemes", async ({ page }) => {
  const problems = watchConsole(page);
  await page.goto("/styleguide/");
  await expect(page.getByRole("heading", { name: "Styleguide" })).toBeVisible();
  for (const name of ["Color", "Type", "Controls", "Status", "Graph"]) {
    await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
  }
  await expect(page.locator(".g-node")).toHaveCount(7);

  const surface = page.locator('.swatch[data-token="surface"] + figcaption .id');
  await page.getByRole("button", { name: "Light" }).click();
  await expect(surface).toHaveText("#ffffff");
  await page.getByRole("button", { name: "Dark" }).click();
  await expect(surface).toHaveText("#1a1e26");
  expectClean(problems);
});
