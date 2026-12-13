import { api } from "./api";

/** The mail server as the API shows it: never the password itself. */
export interface SmtpView {
  host: string;
  port: number;
  username: string;
  from: string;
  security: "starttls" | "tls" | "none";
  hasPassword: boolean;
}

/** The settings form: the password field starts empty. */
export interface SmtpForm {
  host: string;
  port: number | string;
  username: string;
  password: string;
  from: string;
  security: string;
}

export const fetchSmtp = (): Promise<SmtpView> => api<SmtpView>("GET", "settings/smtp");

/** Sends a code through the new settings to the signed-in owner. */
export const startSmtpChange = (form: SmtpForm): Promise<{ sentTo: string }> =>
  api<{ sentTo: string }>("POST", "settings/smtp", smtpPayload(form));

export const confirmSmtpChange = (code: string): Promise<SmtpView> =>
  api<SmtpView>("POST", "settings/smtp/confirm", { code: code.trim() });

export const formOf = (v: SmtpView): SmtpForm => ({
  host: v.host,
  port: v.port,
  username: v.username,
  password: "",
  from: v.from,
  security: v.security,
});

/** The request body: trimmed text and a numeric port. An empty password
 * keeps the stored one (the server allows it for the same host and user). */
export const smtpPayload = (f: SmtpForm) => ({
  host: f.host.trim(),
  port: Number(f.port),
  username: f.username.trim(),
  password: f.password,
  from: f.from.trim(),
  security: f.security,
});

/** Whether the stored password would be kept: same host and username. */
export const keepsPassword = (v: SmtpView, f: SmtpForm): boolean =>
  v.hasPassword &&
  f.password === "" &&
  f.host.trim() === v.host &&
  f.username.trim() === v.username;
