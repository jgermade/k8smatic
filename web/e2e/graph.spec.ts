import { expect, test } from "@playwright/test";
import { expectClean, watchConsole } from "./helpers";

// The graph component on the styleguide, drawing the sample cluster
// (src/lib/graph.sample.ts): layout in the ELK worker, groups, replicas,
// details, pan and zoom, all under the CSP.
test("the resource graph lays out, collapses, selects and zooms", async ({ page }) => {
  const problems = watchConsole(page);
  await page.goto("/styleguide/#graph");
  const graph = page.locator("#graph");

  // Laid out by ELK: kube-system starts collapsed into one node.
  await expect(graph.locator(".g-node")).toHaveCount(11);
  await expect(graph.locator('.g-node[data-id="ns:kube-system"]')).toBeVisible();
  await expect(graph.locator(".g-group")).toHaveCount(3);

  // A Deployment's three Pods are one node.
  const pods = graph.locator('.g-node[data-id="pods:apps/Deployment/shop/web"]');
  await expect(pods).toContainText("3 pods");

  // Collapsing the release turns it into a node; expanding brings it back.
  await graph.getByRole("button", { name: "Collapse release shop/web" }).click();
  await expect(graph.locator('.g-node[data-id="rel:shop:shop/web"]')).toContainText("6 objects");
  await expect(pods).toHaveCount(0);
  await graph.locator('.g-node[data-id="rel:shop:shop/web"]').click();
  await graph.getByRole("button", { name: "Expand release" }).click();
  await expect(pods).toBeVisible();

  // Selecting a node opens its details.
  await pods.click();
  const details = graph.getByRole("complementary", { name: "Details" });
  await expect(details).toContainText("web-5d8f-c: Pod phase not available");
  await expect(details.locator(".nd-members li")).toHaveCount(3);
  // Without a cluster behind it (the styleguide) there is only the details tab.
  await expect(details.getByRole("tab")).toHaveCount(0);
  await details.getByRole("button", { name: "Close details" }).click();
  await expect(details).toHaveCount(0);

  // Keyboard: nodes are focusable buttons.
  await graph.locator('.g-node[data-id="apps/StatefulSet/shop/db"]').focus();
  await page.keyboard.press("Enter");
  await expect(details).toContainText("Ready: 0/1");

  // Zoom with the buttons and the wheel changes the scale.
  const layer = graph.locator("svg.rg-canvas > g");
  const scale = async () =>
    Number((await layer.getAttribute("transform"))!.match(/scale\(([\d.]+)\)/)![1]);
  const before = await scale();
  await graph.getByRole("button", { name: "Zoom in" }).click();
  expect(await scale()).toBeGreaterThan(before);
  await graph.locator("svg.rg-canvas").hover({ position: { x: 20, y: 20 } });
  await page.mouse.wheel(0, 400);
  expect(await scale()).toBeLessThan(before * 1.25);

  // Dragging the background pans.
  const t0 = await layer.getAttribute("transform");
  await page.mouse.move(30, 30);
  const box = (await graph.locator("svg.rg-canvas").boundingBox())!;
  await page.mouse.move(box.x + 10, box.y + 10);
  await page.mouse.down();
  await page.mouse.move(box.x + 110, box.y + 60, { steps: 4 });
  await page.mouse.up();
  expect(await layer.getAttribute("transform")).not.toBe(t0);

  expectClean(problems);
});

test("the visual diff tags changes and shows each object's diff", async ({ page }) => {
  const problems = watchConsole(page);
  await page.goto("/styleguide/#visual-diff");
  const graph = page.locator("#visual-diff");
  const node = (id: string) => graph.locator(`.g-node[data-id="${id}"]`);

  await expect(node("core/ConfigMap/shop/web-settings")).toHaveClass(/chg-create/);
  await expect(node("core/ConfigMap/shop/web-settings")).toContainText("add");
  await expect(node("apps/Deployment/shop/web")).toHaveClass(/chg-update/);
  await expect(node("core/PersistentVolumeClaim/shop/uploads")).toContainText("remove");
  await expect(node("core/Service/shop/web")).not.toHaveClass(/chg-/);
  await expect(graph.locator(".g-edge.planned")).toHaveCount(1);
  await expect(graph.locator('.g-group[data-group="rel:shop:shop/web"]')).toContainText(
    "3 changed",
  );

  await node("apps/Deployment/shop/web").click();
  const details = graph.getByRole("complementary", { name: "Details" });
  await details.getByRole("tab", { name: "Diff" }).click();
  await expect(details.locator(".dl-del")).toHaveText("-  replicas: 3");
  await expect(details.locator(".dl-add")).toHaveText("+  replicas: 4");
  await details.getByRole("button", { name: "Close details" }).click();

  // An object that does not exist yet has nothing live to read.
  await node("core/ConfigMap/shop/web-settings").click();
  await expect(details.getByRole("tab")).toHaveText(["Details", "Diff"]);
  await expect(details).toContainText("Not in the cluster yet");
  expectClean(problems);
});
