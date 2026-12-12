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
