// Conversion between the server's JSON passkey options/answers (binary fields
// in base64url) and the browser's WebAuthn API (ArrayBuffers). Written out
// rather than relying on PublicKeyCredential.parse*FromJSON / toJSON, which
// not every supported browser has yet.

export function b64urlToBytes(s: string): Uint8Array<ArrayBuffer> {
  const pad = "=".repeat((4 - (s.length % 4)) % 4);
  const bin = atob((s + pad).replace(/-/g, "+").replace(/_/g, "/"));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function bytesToB64url(buf: ArrayBuffer | ArrayBufferView): string {
  const bytes =
    buf instanceof ArrayBuffer
      ? new Uint8Array(buf)
      : new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

interface JSONDescriptor {
  id: string;
  type: string;
  transports?: string[];
}

function descriptors(
  list: JSONDescriptor[] | undefined,
): PublicKeyCredentialDescriptor[] | undefined {
  return list?.map((d) => ({
    ...d,
    type: "public-key",
    id: b64urlToBytes(d.id),
    transports: d.transports as AuthenticatorTransport[] | undefined,
  }));
}

/** Options from /api/passkeys/register/begin -> navigator.credentials.create. */
export function creationOptions(json: {
  publicKey: Record<string, any>;
}): CredentialCreationOptions {
  const pk = json.publicKey;
  return {
    publicKey: {
      ...pk,
      challenge: b64urlToBytes(pk.challenge),
      user: { ...pk.user, id: b64urlToBytes(pk.user.id) },
      excludeCredentials: descriptors(pk.excludeCredentials),
    } as unknown as PublicKeyCredentialCreationOptions,
  };
}

/** Options from /api/passkeys/login/begin -> navigator.credentials.get. */
export function requestOptions(json: { publicKey: Record<string, any> }): CredentialRequestOptions {
  const pk = json.publicKey;
  return {
    publicKey: {
      ...pk,
      challenge: b64urlToBytes(pk.challenge),
      allowCredentials: descriptors(pk.allowCredentials),
    } as unknown as PublicKeyCredentialRequestOptions,
  };
}

/** The browser's answer -> the JSON the server parses. */
export function credentialJSON(cred: PublicKeyCredential): Record<string, unknown> {
  const r = cred.response;
  const response: Record<string, unknown> = { clientDataJSON: bytesToB64url(r.clientDataJSON) };
  if ("attestationObject" in r) {
    const att = r as AuthenticatorAttestationResponse;
    response.attestationObject = bytesToB64url(att.attestationObject);
    response.transports = att.getTransports?.() ?? [];
  } else {
    const as = r as AuthenticatorAssertionResponse;
    response.authenticatorData = bytesToB64url(as.authenticatorData);
    response.signature = bytesToB64url(as.signature);
    if (as.userHandle) response.userHandle = bytesToB64url(as.userHandle);
  }
  return {
    id: cred.id,
    rawId: bytesToB64url(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response,
  };
}

/** Whether this browser can use passkeys at all. */
export function passkeysSupported(): boolean {
  return typeof window !== "undefined" && "PublicKeyCredential" in window && window.isSecureContext;
}
