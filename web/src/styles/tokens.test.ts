import { describe, expect, it } from "vite-plus/test";
import css from "./tokens.css?raw";

// Reads `--name: light-dark(#light, #dark);` from tokens.css.
function tokens(): Map<string, [string, string]> {
  const out = new Map<string, [string, string]>();
  for (const m of css.matchAll(/--([a-z-]+):\s*light-dark\((#[0-9a-f]{6}),\s*(#[0-9a-f]{6})\)/g)) {
    out.set(m[1], [m[2], m[3]]);
  }
  return out;
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

export function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

// [text, background]: every pair the styles actually put together.
const pairs: [string, string][] = [
  ...["fg", "fg-muted", "accent", "ok", "warn", "bad", "unknown", "change"].flatMap(
    (t): [string, string][] => [
      [t, "surface"],
      [t, "bg"],
      [t, "surface-sunken"],
      [t, "surface-raised"],
    ],
  ),
  ...["fg", "fg-muted", "accent", "ok", "warn", "bad", "unknown", "change"].flatMap(
    (t): [string, string][] => [[t, "node"]],
  ),
  // On the board itself only group labels are text; health marks are shapes.
  ["board-fg", "board"],
  ["fg-subtle", "surface"],
  ["fg-subtle", "surface-sunken"],
  ["ok", "ok-soft"],
  ["warn", "warn-soft"],
  ["bad", "bad-soft"],
  ["unknown", "unknown-soft"],
  ["change", "change-soft"],
  ["fg", "accent-soft"],
  ["accent-fg", "accent"],
  ["bg", "fg"], // primary button: paper on ink
  ["surface", "bad"], // danger button
  ["chrome-fg", "chrome-bg"],
  ["chrome-muted", "chrome-bg"],
  ["chrome-accent", "chrome-bg"],
];

describe("design tokens", () => {
  const t = tokens();

  it("are all read from the file", () => {
    expect(t.size).toBeGreaterThanOrEqual(20);
    for (const [a, b] of pairs) {
      expect(t.has(a), a).toBe(true);
      expect(t.has(b), b).toBe(true);
    }
  });

  for (const [scheme, i] of [
    ["light", 0],
    ["dark", 1],
  ] as const) {
    it(`meet WCAG AA for text in the ${scheme} scheme`, () => {
      const failing = pairs
        .map(([a, b]) => ({ pair: `${a} on ${b}`, ratio: contrast(t.get(a)![i], t.get(b)![i]) }))
        .filter((p) => p.ratio < 4.5)
        .map((p) => `${p.pair}: ${p.ratio.toFixed(2)}`);
      expect(failing).toEqual([]);
    });
  }

  it("computes known ratios", () => {
    expect(contrast("#000000", "#ffffff")).toBeCloseTo(21, 5);
    expect(contrast("#777777", "#ffffff")).toBeCloseTo(4.48, 2);
  });
});
