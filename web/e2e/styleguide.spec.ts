import { expect, test } from "@playwright/test";
import { expectClean, watchConsole } from "./helpers";

test("the styleguide renders under the CSP in both schemes", async ({ page }) => {
  const problems = watchConsole(page);
  await page.goto("/styleguide/");
  await expect(page.getByRole("heading", { name: "Styleguide" })).toBeVisible();
  for (const name of ["Color", "Type", "Controls", "Status", "Graph"]) {
    await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
  }
  await expect(page.locator("#graph .g-node")).toHaveCount(11);

  const surface = page.locator('.swatch[data-token="surface"] + figcaption .id');
  await page.getByRole("button", { name: "Light" }).click();
  await expect(surface).toHaveText("#fefdfa");
  await page.getByRole("button", { name: "Dark" }).click();
  await expect(surface).toHaveText("#26272e");
  expectClean(problems);
});

test("glyphs are SVG and controls are drawn, not native", async ({ page }) => {
  await page.goto("/styleguide/");
  await expect(page.getByRole("heading", { name: "Styleguide" })).toBeVisible();

  // No Unicode symbols in rendered text: every glyph is an SVG.
  const text = await page.locator("body").innerText();
  expect(text.match(/[^\t\n\r\x20-\x7E]/g) ?? []).toEqual([]);

  // Checkboxes and radios: the native input is invisible, an SVG draws it.
  const inputs = page.locator('input[type="checkbox"], input[type="radio"]');
  expect(await inputs.count()).toBeGreaterThan(0);
  for (const input of await inputs.all()) {
    expect(await input.evaluate((e) => getComputedStyle(e).opacity)).toBe("0");
    await expect(input.locator("+ svg")).toBeVisible();
  }
  const dryRun = page.getByLabel("Dry run");
  await page.getByText("Dry run").click();
  await expect(dryRun).toBeChecked();

  // Selects are customizable: a button with <selectedcontent>.
  const select = page.locator("#controls select");
  expect(await select.evaluate((e) => getComputedStyle(e).appearance)).toBe("base-select");
  await expect(select.locator("selectedcontent")).toHaveText("default");
  await select.selectOption("kube-system");
  await expect(select.locator("selectedcontent")).toHaveText("kube-system");
});
