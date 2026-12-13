import { describe, expect, test } from "vite-plus/test";
import { formOf, keepsPassword, smtpPayload, type SmtpView } from "./settings";

const view: SmtpView = {
  host: "smtp.example.com",
  port: 587,
  username: "u",
  from: "k8smatic <k@example.com>",
  security: "starttls",
  hasPassword: true,
};

describe("SMTP settings", () => {
  test("the form starts from the stored settings with an empty password", () => {
    expect(formOf(view)).toEqual({
      host: "smtp.example.com",
      port: 587,
      username: "u",
      password: "",
      from: "k8smatic <k@example.com>",
      security: "starttls",
    });
  });

  test("the payload trims text and sends a numeric port", () => {
    const f = { ...formOf(view), host: " smtp.example.com ", port: "2525", password: " pw " };
    expect(smtpPayload(f)).toMatchObject({
      host: "smtp.example.com",
      port: 2525,
      password: " pw ",
    });
  });

  test("the stored password is kept only for the same host and username", () => {
    expect(keepsPassword(view, formOf(view))).toBe(true);
    expect(keepsPassword(view, { ...formOf(view), port: 465 })).toBe(true);
    expect(keepsPassword(view, { ...formOf(view), host: "other.example.com" })).toBe(false);
    expect(keepsPassword(view, { ...formOf(view), username: "v" })).toBe(false);
    expect(keepsPassword(view, { ...formOf(view), password: "new" })).toBe(false);
    expect(keepsPassword({ ...view, hasPassword: false }, formOf(view))).toBe(false);
  });
});
