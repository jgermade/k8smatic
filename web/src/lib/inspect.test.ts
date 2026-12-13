import { describe, expect, test } from "vite-plus/test";
import { age, podsOf, shortTimes, splitRelease } from "./inspect";

describe("inspect helpers", () => {
  test("splitRelease", () => {
    expect(splitRelease("shop/web")).toEqual({ namespace: "shop", name: "web" });
    expect(splitRelease("web")).toBeNull();
    expect(splitRelease(undefined)).toBeNull();
  });

  test("podsOf keeps only Pods", () => {
    expect(
      podsOf(["core/Pod/shop/web-a", "apps/Deployment/shop/web", "core/Pod/shop/web-b"]),
    ).toEqual([
      { namespace: "shop", name: "web-a" },
      { namespace: "shop", name: "web-b" },
    ]);
  });

  test("shortTimes trims log timestamps to the time", () => {
    expect(shortTimes("2026-12-12T10:00:01.123456789Z started\n2026-12-12T10:00:02Z ready\n")).toBe(
      "10:00:01 started\n10:00:02 ready\n",
    );
    expect(shortTimes("no timestamp here")).toBe("no timestamp here");
  });

  test("age", () => {
    const now = Date.parse("2026-12-12T10:00:00Z");
    expect(age("2026-12-12T09:59:30Z", now)).toBe("30s ago");
    expect(age("2026-12-12T09:15:00Z", now)).toBe("45m ago");
    expect(age("2026-12-11T09:00:00Z", now)).toBe("1d ago");
  });
});
