import { describe, expect, it } from "vitest";
import type { Look } from "../types";
import { geometry, isDark, MEASURE, pageCss } from "./look";

const LOOK: Look = {
  font: null, size: 19, lineHeight: 1.6, margin: "normal", columns: 2,
  colors: { page: "#fffdf9", ink: "#2b2a26", accent: "#2f4a3a", highlight: "#ffe28a", hit: "#bfe0c9", selection: "#cfe0d5" },
};

describe("geometry", () => {
  it("makes one step a whole screen, or 1 px less when the width does not divide", () => {
    for (let w = 320; w < 2600; w += 7) {
      for (const columns of [1, 2] as const) {
        for (const margin of ["narrow", "normal", "wide"] as const) {
          const g = geometry(w, 800, { columns, margin, size: 19 });
          expect(w - g.step).toBeGreaterThanOrEqual(0);
          expect(w - g.step).toBeLessThan(columns);
          expect(g.gap).toBe(2 * g.pad);
        }
      }
    }
  });

  it("takes the margins by the kind of box", () => {
    // Large text, so that the widest line does not come into it.
    const pad = (w: number, columns: 1 | 2, margin: Look["margin"]) => geometry(w, 800, { columns, margin, size: 22 }).pad;
    expect([pad(1000, 2, "narrow"), pad(1000, 2, "normal"), pad(1000, 2, "wide")]).toEqual([45, 62, 90]);
    expect([pad(1000, 1, "narrow"), pad(1000, 1, "normal"), pad(1000, 1, "wide")]).toEqual([80, 120, 170]);
    expect([pad(400, 1, "narrow"), pad(400, 1, "normal"), pad(400, 1, "wide")]).toEqual([20, 28, 40]);
  });

  it("keeps a single page's lines readable in a wide window: the rest is margin", () => {
    for (const margin of ["narrow", "normal", "wide"] as const) {
      for (const size of [14, 19, 30]) {
        const g = geometry(1600, 900, { columns: 1, margin, size });
        expect(g.column).toBeLessThanOrEqual(MEASURE[margin] * size + 1);
        expect(Math.abs(g.width - 2 * g.pad - g.column)).toBeLessThanOrEqual(1); // in the middle
      }
    }
    // Where the margins leave a short line anyway, nothing changes: an iPad held upright.
    expect(geometry(820, 1100, { columns: 1, margin: "normal", size: 19 }).pad).toBe(98);
    // Two pages and a phone keep their margins.
    expect(geometry(1600, 900, { columns: 2, margin: "normal", size: 19 }).pad).toBe(99);
    expect(geometry(390, 800, { columns: 1, margin: "normal", size: 19 }).pad).toBe(27);
  });
});

describe("isDark", () => {
  it("knows the reader's three papers", () => {
    expect(["#fffdf9", "#f6ead3", "#1f1e1b", "#000", "#fff", "white"].map(isDark)).toEqual([false, false, true, true, false, false]);
  });
});

describe("pageCss", () => {
  const css = (l: Partial<Look> = {}) => pageCss(geometry(1372, 800, LOOK), { ...LOOK, ...l });

  it("sets a font only when one is chosen, and leaves program text alone", () => {
    expect(css()).not.toMatch(/font-family:[^}]*!important/);
    expect(css({ font: "Georgia" })).toMatch(/:not\(pre,pre \*,code.*\{font-family:Georgia,.*!important\}/);
  });

  it("does not let a setting end its rule", () => {
    const bad = css({ font: "x}</style>body{display:none", colors: { ...LOOK.colors, page: "red;} * {color:blue" } });
    expect(bad).not.toContain("</style");
    expect(bad).not.toContain("body{display");
    expect(bad).not.toContain("* {color:blue");
  });

  it("puts paper behind see-through drawings only in the dark", () => {
    expect(css()).not.toContain('.png" i');
    expect(css({ colors: { ...LOOK.colors, page: "#1f1e1b" } })).toContain('.png" i');
  });
});
