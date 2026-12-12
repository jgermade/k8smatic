import { describe, expect, it } from "vite-plus/test";
import { apiUrl } from "./api";

describe("apiUrl", () => {
  it("joins paths under the API base", () => {
    expect(apiUrl("status")).toBe("/api/status");
  });

  it("strips leading slashes", () => {
    expect(apiUrl("//graph")).toBe("/api/graph");
  });
});

describe("setupTokenFromHash", async () => {
  const { setupTokenFromHash } = await import("./api");
  it("reads the token from the setup link", () => {
    expect(setupTokenFromHash("#setup=abc_DEF-123")).toBe("abc_DEF-123");
    expect(setupTokenFromHash("#x=1&setup=tok")).toBe("tok");
  });
  it("ignores anything else", () => {
    expect(setupTokenFromHash("")).toBe("");
    expect(setupTokenFromHash("#nosetup=tok")).toBe("");
    expect(setupTokenFromHash("#setup=<script>")).toBe("");
  });
});

describe("defaultPasskeyName", async () => {
  const { defaultPasskeyName } = await import("./session");
  it("names common browsers", () => {
    expect(
      defaultPasskeyName(
        "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36",
      ),
    ).toBe("Chrome on Linux");
    expect(
      defaultPasskeyName(
        "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15",
      ),
    ).toBe("Safari on macOS");
    expect(defaultPasskeyName("curl/8")).toBe("Browser");
  });
});
