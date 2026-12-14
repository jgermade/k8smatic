import { expect, test, type BrowserContext, type Page } from "@playwright/test";
import { addAuthenticator, env, expectClean, takeCode, takeMail, watchConsole } from "./helpers";

const OWNER = "owner@example.com";
const ADMIN = "admin@example.com";

test.describe.configure({ mode: "serial" });

// The owner's browser, with its authenticator, lives across the tests.
let ownerContext: BrowserContext;
let owner: Page;
let ownerProblems: string[];

test.beforeAll(async ({ browser }) => {
  ownerContext = await browser.newContext();
  owner = await ownerContext.newPage();
  ownerProblems = watchConsole(owner);
  await addAuthenticator(ownerContext, owner);
});

test.afterAll(async () => {
  await ownerContext.close();
});

test("the setup link makes the first owner and registers a passkey", async () => {
  await owner.goto(`/#setup=${env.setupToken}`);
  await expect(owner.getByLabel("Owner email")).toBeVisible();
  // The secret token is taken out of the address bar.
  expect(owner.url()).not.toContain("setup=");

  await owner.getByLabel("Owner email").fill(OWNER);
  await owner.getByLabel("Host", { exact: true }).fill("127.0.0.1");
  await owner.getByLabel("Port", { exact: true }).fill(env.smtpPort);
  await owner.getByLabel("Security").selectOption("none");
  await owner.getByRole("button", { name: "Send code" }).click();

  await owner.getByLabel("Code", { exact: true }).fill("000000");
  const code = await takeCode(OWNER);
  // A wrong code is refused and the right one still works.
  await owner.getByRole("button", { name: "Confirm" }).click();
  await expect(owner.getByRole("alert")).toContainText("invalid or expired code");
  await owner.getByLabel("Code", { exact: true }).fill(code);
  await owner.getByRole("button", { name: "Confirm" }).click();

  await owner.getByRole("button", { name: "Register a passkey" }).click();
  // The live graph is the first view.
  await expect(owner.getByRole("heading", { name: "Resource graph" })).toBeVisible();
  await expect(owner.getByText(`${OWNER} (owner)`)).toBeVisible();
  if (env.realCluster) {
    await expect(owner.locator(".g-node").first()).toBeVisible();
    await expect(owner.getByRole("status")).toHaveText("live");
    // The details panel reads events from the cluster, as the user.
    await owner.locator(".g-node").first().click();
    const details = owner.getByRole("complementary", { name: "Details" });
    await details.getByRole("tab", { name: "Events" }).click();
    await expect(details.getByRole("button", { name: "Refresh" })).toBeEnabled();
    await expect(details.getByRole("alert")).toHaveCount(0);
    await details.getByRole("button", { name: "Close details" }).click();

    // The visual diff: with a stack file the plan comes back (rendered and
    // compared as the user); without one the UI says how to get it.
    await owner.getByRole("button", { name: "Compare with stack" }).click();
    if (env.withStack) {
      await expect(owner.locator(".diff-bar")).toContainText(/matches stack|Applying stack/, {
        timeout: 60_000,
      });
      if (env.workload) await actOnWorkload(owner, env.workload);
      await owner.getByRole("button", { name: "Close the comparison" }).click();
      await expect(owner.locator(".diff-bar")).toHaveCount(0);
    } else {
      await expect(owner.getByRole("alert")).toContainText("no stack file");
    }
  } else {
    await expect(owner.getByRole("alert")).toContainText("cluster watch failed");
  }

  await owner.getByRole("button", { name: "Status" }).click();
  await expect(owner.getByRole("heading", { name: "Cluster" })).toBeVisible();
  if (env.realCluster) {
    await expect(owner.getByText(/Kubernetes v\d/)).toBeVisible();
  } else {
    await expect(owner.getByRole("alert")).toContainText("cluster request failed");
  }

  // The Stack page: `k8smatic ui -f` shows the file read-only; without one
  // it says how to start with one. (The editable ConfigMap is `serve` only.)
  await owner.getByRole("button", { name: "Stack" }).click();
  await expect(owner.getByRole("heading", { name: "Stack" })).toBeVisible();
  if (env.withStack) {
    await expect(owner.locator("pre.stack-text")).toContainText("releases:");
    await expect(owner.locator("textarea")).toHaveCount(0);
  } else {
    await expect(owner.getByText("started without a stack file")).toBeVisible();
  }

  // Settings: the owner changes the mail server's From address; it is saved
  // only after the code sent through it is entered.
  await owner.getByRole("button", { name: "Settings" }).click();
  await expect(owner.getByLabel("Host", { exact: true })).toHaveValue("127.0.0.1");
  await owner.getByLabel("From address").fill("Ops <ops@example.com>");
  await owner.getByRole("button", { name: "Send code" }).click();
  await owner.getByLabel("Code", { exact: true }).fill(await takeCode(OWNER));
  await owner.getByRole("button", { name: "Save" }).click();
  await expect(owner.getByRole("status")).toContainText("Saved");
  await expect(owner.getByLabel("From address")).toHaveValue("Ops <ops@example.com>");

  await owner.getByRole("button", { name: "Account" }).click();
  await expect(owner.locator(".list li")).toHaveCount(1);
  expectClean(ownerProblems);
});

test("the setup token works only once", async ({ page }) => {
  await page.goto(`/#setup=${env.setupToken}`);
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
  const res = await page.request.post("/api/setup/token", {
    data: { token: env.setupToken },
    headers: { Origin: env.base },
  });
  expect(res.status()).toBe(409);
});

test("the owner invites an admin", async () => {
  await owner.getByRole("button", { name: "Users" }).click();
  await owner.getByLabel("Email to invite").fill(ADMIN);
  await owner.getByRole("button", { name: "Invite" }).click();
  await expect(owner.getByRole("status")).toHaveText(`Invitation sent to ${ADMIN}.`);
  await expect(owner.locator(`tr[data-email="${ADMIN}"]`)).toContainText("0");

  const mail = await takeMail(ADMIN);
  expect(mail).toContain(`${OWNER} invited you`);
  expect(mail).toContain(env.base);
  expectClean(ownerProblems);
});

test("the owner signs in again with the passkey", async () => {
  await owner.getByRole("button", { name: "Sign out" }).click();
  await owner.getByRole("button", { name: "Sign in with a passkey" }).click();
  await expect(owner.getByText(`${OWNER} (owner)`)).toBeVisible();
  expectClean(ownerProblems);
});

test("an admin signs in with an emailed code and cannot manage users", async ({ page }) => {
  const problems = watchConsole(page);
  await page.goto("/");
  await page.getByRole("button", { name: "Use an email code instead" }).click();
  await page.getByLabel("Email", { exact: true }).fill(ADMIN);
  await page.getByRole("button", { name: "Send code" }).click();
  await page.getByLabel("Code", { exact: true }).fill(await takeCode(ADMIN));
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText(`${ADMIN} (admin)`)).toBeVisible();

  await page.getByRole("button", { name: "Users" }).click();
  await expect(page.getByText("Only owners can invite or change users.")).toBeVisible();
  await expect(page.getByLabel("Email to invite")).toHaveCount(0);
  // And the API agrees, whatever the page shows.
  const res = await page.request.post("/api/users", {
    data: { email: "x@example.com", role: "owner" },
    headers: { Origin: env.base },
  });
  expect(res.status()).toBe(403);
  // No Settings for admins, and the API agrees.
  await expect(page.getByRole("button", { name: "Settings" })).toHaveCount(0);
  expect((await page.request.get("/api/settings/smtp")).status()).toBe(403);
  expectClean(problems);
});

test("an unknown address gets the same answer and no email", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Use an email code instead" }).click();
  await page.getByLabel("Email", { exact: true }).fill("nobody@example.com");
  await page.getByRole("button", { name: "Send code" }).click();
  await expect(page.getByText("If nobody@example.com has access")).toBeVisible();
  const res = await fetch(`${env.mailpit}/api/v1/search?query=to:nobody@example.com`);
  expect(((await res.json()) as { messages: unknown[] | null }).messages ?? []).toHaveLength(0);
});

// Scale a Deployment of the stack (temporary: the comparison shows the
// drift), roll its release back, then apply the stack to undo both.
async function actOnWorkload(page: Page, id: string) {
  const bar = page.locator(".diff-bar");
  const details = page.getByRole("complementary", { name: "Details" });
  const applyAll = async () => {
    await bar.getByRole("button", { name: "Apply" }).click();
    await page
      .getByRole("alertdialog", { name: "Confirm apply" })
      .getByRole("button", { name: "Confirm" })
      .click();
    await expect(page.getByText("Applied.")).toBeVisible({ timeout: 120_000 });
    await expect(bar).toContainText("matches stack", { timeout: 60_000 });
  };
  // Apply when the (finished) comparison shows anything to do.
  const applyIfNeeded = async () => {
    await expect(bar.getByRole("button", { name: "Compare again" })).toBeEnabled({
      timeout: 60_000,
    });
    if (!(await bar.textContent())?.includes("matches stack")) await applyAll();
  };
  await applyIfNeeded();

  await page.locator(`.g-node[data-id="${id}"]`).click();
  await details.getByRole("tab", { name: "Actions" }).click();
  await details.getByLabel("Replicas").fill("3");
  await details.getByRole("button", { name: "Scale" }).click();
  const confirm = details.getByRole("alertdialog", { name: "Confirm" });
  await expect(confirm).toContainText("Temporary");
  await confirm.getByRole("button", { name: "Confirm" }).click();
  await expect(details.getByRole("status")).toContainText("scaled to 3");
  // The comparison refreshes by itself and shows the drift.
  await expect(bar).toContainText("change 1", { timeout: 60_000 });

  await details.getByRole("button", { name: /^Roll back to revision \d+$/ }).click();
  await expect(confirm).toContainText("next k8smatic apply returns");
  await confirm.getByRole("button", { name: "Confirm" }).click();
  await expect(details.getByRole("status")).toContainText("rolled back", { timeout: 120_000 });
  await details.getByRole("button", { name: "Close details" }).click();

  await applyIfNeeded();
}
