import { expect, type BrowserContext, type Page } from "@playwright/test";

export const env = {
  base: process.env.E2E_BASE ?? "",
  setupToken: process.env.E2E_SETUP_TOKEN ?? "",
  mailpit: process.env.E2E_MAILPIT ?? "",
  smtpPort: process.env.E2E_SMTP_PORT ?? "",
  realCluster: process.env.E2E_CLUSTER === "real",
  /** The UI was started with a stack file (E2E_STACK). */
  withStack: process.env.E2E_WITH_STACK === "yes",
  /** Graph ID of a Deployment of the stack to act on (E2E_WORKLOAD). */
  workload: process.env.E2E_WORKLOAD ?? "",
};

interface MailpitSummary {
  ID: string;
}

/** Waits for the newest email to `to` in Mailpit, deletes it and returns its text. */
export async function takeMail(to: string): Promise<string> {
  for (let i = 0; i < 100; i++) {
    const res = await fetch(`${env.mailpit}/api/v1/search?query=${encodeURIComponent(`to:${to}`)}`);
    const list = (await res.json()) as { messages: MailpitSummary[] | null };
    const id = list.messages?.[0]?.ID;
    if (id) {
      const msg = (await (await fetch(`${env.mailpit}/api/v1/message/${id}`)).json()) as {
        Text: string;
      };
      await fetch(`${env.mailpit}/api/v1/messages`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ IDs: [id] }),
      });
      return msg.Text;
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`no email to ${to}`);
}

/** The 6-digit code of the newest email to `to`. */
export async function takeCode(to: string): Promise<string> {
  const code = /\b\d{6}\b/.exec(await takeMail(to))?.[0];
  if (!code) throw new Error(`the email to ${to} has no code`);
  return code;
}

/** Gives the context a platform authenticator that holds passkeys and verifies the user. */
export async function addAuthenticator(context: BrowserContext, page: Page): Promise<void> {
  const cdp = await context.newCDPSession(page);
  await cdp.send("WebAuthn.enable");
  await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });
}

/**
 * Collects console errors, warnings and page errors (CSP violations among them).
 * Failed requests are left out: the tests assert the answers through the UI.
 */
export function watchConsole(page: Page): string[] {
  const problems: string[] = [];
  page.on("console", (m) => {
    if (
      (m.type() === "error" || m.type() === "warning") &&
      !m.text().startsWith("Failed to load resource")
    ) {
      problems.push(`${m.type()}: ${m.text()}`);
    }
  });
  page.on("pageerror", (e) => problems.push(`pageerror: ${e.message}`));
  return problems;
}

export function expectClean(problems: string[]): void {
  expect(problems, "console errors, warnings or CSP violations").toEqual([]);
}
