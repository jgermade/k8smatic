import { api, type User } from "./api";
import { creationOptions, credentialJSON, requestOptions } from "./webauthn";

interface Ceremony {
  ceremonyId: string;
  options: { publicKey: Record<string, any> };
}

/** Signs in with a passkey the user picks in the browser's dialog. */
export async function signInWithPasskey(): Promise<User> {
  const begin = await api<Ceremony>("POST", "passkeys/login/begin");
  const cred = (await navigator.credentials.get(
    requestOptions(begin.options),
  )) as PublicKeyCredential | null;
  if (!cred) throw new Error("No passkey was chosen.");
  return api<User>("POST", "passkeys/login/finish", {
    ceremonyId: begin.ceremonyId,
    credential: credentialJSON(cred),
  });
}

/** Registers a new passkey for the signed-in user. */
export async function registerPasskey(name: string): Promise<void> {
  const begin = await api<Ceremony>("POST", "passkeys/register/begin");
  const cred = (await navigator.credentials.create(
    creationOptions(begin.options),
  )) as PublicKeyCredential | null;
  if (!cred) throw new Error("No passkey was created.");
  await api("POST", "passkeys/register/finish", {
    ceremonyId: begin.ceremonyId,
    name,
    credential: credentialJSON(cred),
  });
}

/** A default passkey name from the browser and platform, e.g. "Chrome on Linux". */
export function defaultPasskeyName(ua: string): string {
  const browser = /Edg\//.test(ua)
    ? "Edge"
    : /Firefox\//.test(ua)
      ? "Firefox"
      : /Chrome\//.test(ua)
        ? "Chrome"
        : /Safari\//.test(ua)
          ? "Safari"
          : "Browser";
  const os = /Android/.test(ua)
    ? "Android"
    : /iPhone|iPad/.test(ua)
      ? "iOS"
      : /Mac OS X/.test(ua)
        ? "macOS"
        : /Windows/.test(ua)
          ? "Windows"
          : /Linux/.test(ua)
            ? "Linux"
            : "";
  return os ? `${browser} on ${os}` : browser;
}
