import { describe, expect, it } from "vite-plus/test";
import { b64urlToBytes, bytesToB64url, creationOptions, requestOptions } from "./webauthn";

describe("base64url", () => {
  it("round-trips every byte value without padding", () => {
    const all = new Uint8Array(256).map((_, i) => i);
    const s = bytesToB64url(all);
    expect(s).not.toMatch(/[+/=]/);
    expect(Array.from(b64urlToBytes(s))).toEqual(Array.from(all));
  });

  it("decodes lengths that need padding", () => {
    expect(Array.from(b64urlToBytes("AQ"))).toEqual([1]);
    expect(Array.from(b64urlToBytes("AQI"))).toEqual([1, 2]);
    expect(bytesToB64url(new Uint8Array([0xfb, 0xff]))).toBe("-_8");
  });
});

describe("options", () => {
  it("decodes the binary fields of creation options and keeps the rest", () => {
    const o = creationOptions({
      publicKey: {
        challenge: "AQID",
        rp: { id: "localhost", name: "k8smatic" },
        user: { id: "BAU", name: "o@example.com", displayName: "o@example.com" },
        pubKeyCredParams: [{ type: "public-key", alg: -7 }],
        excludeCredentials: [{ type: "public-key", id: "Bg", transports: ["internal"] }],
        authenticatorSelection: { residentKey: "required", userVerification: "required" },
      },
    }).publicKey!;
    expect(Array.from(new Uint8Array(o.challenge as ArrayBuffer))).toEqual([1, 2, 3]);
    expect(Array.from(new Uint8Array(o.user.id as ArrayBuffer))).toEqual([4, 5]);
    expect(Array.from(new Uint8Array(o.excludeCredentials![0].id as ArrayBuffer))).toEqual([6]);
    expect(o.rp.id).toBe("localhost");
    expect(o.authenticatorSelection?.userVerification).toBe("required");
  });

  it("handles request options without an allow list", () => {
    const o = requestOptions({
      publicKey: { challenge: "AQID", rpId: "localhost", userVerification: "required" },
    }).publicKey!;
    expect(o.allowCredentials).toBeUndefined();
    expect(o.rpId).toBe("localhost");
  });
});
