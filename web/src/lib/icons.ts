// Every glyph in the UI is an SVG path from here: no Unicode symbols in text
// (no check marks, arrows, bullets or middle dots). All paths sit on a
// 16x16 viewBox; stroked icons use the .icon class, filled shapes .shape.

/** Stroked icons (fill none, stroke currentColor). */
export const ICON = {
  check: "M3.5 8.5 L6.5 11.5 L12.5 4.5",
  caret: "M4 6 L8 10 L12 6",
  plus: "M8 3 L8 13 M3 8 L13 8",
  minus: "M3 8 L13 8",
  close: "M4 4 L12 12 M12 4 L4 12",
} as const;

/** Health shapes, filled with currentColor: a state never relies on color alone. */
export const SHAPE: Record<string, string> = {
  // dot
  healthy: "M8 3 A5 5 0 1 1 8 13 A5 5 0 1 1 8 3 Z",
  // half-filled ring
  progressing: "M8 2.5 A5.5 5.5 0 1 1 8 13.5 A5.5 5.5 0 1 1 8 2.5 Z M8 4 L8 12 A4 4 0 0 1 8 4 Z",
  // triangle
  unhealthy: "M8 2.5 L14 13.5 L2 13.5 Z",
  missing: "M8 2.5 L14 13.5 L2 13.5 Z",
  // ring
  unknown:
    "M8 2.5 A5.5 5.5 0 1 1 8 13.5 A5.5 5.5 0 1 1 8 2.5 Z M8 4 A4 4 0 1 0 8 12 A4 4 0 1 0 8 4 Z",
};

/** The shape for a health word; unknown words get the ring. */
export const shapeFor = (health: string): string => SHAPE[health] ?? SHAPE.unknown;
