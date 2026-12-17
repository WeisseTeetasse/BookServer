// Landscape colours (docs/widgets.md "Landscape colours"): parts take palette hues, keep the scene's lightness, muted chroma; grey covers keep the warm default.
import { describe, expect, it } from "vitest";
import { hexToOklch, sceneColors, type SceneColors } from "./sceneColors";

type Lch = { l: number; c: number; h: number };
const PARTS = ["skyTop", "skyBottom", "far", "mid", "near", "pines", "water"] as const;

function parse(css: string): Lch {
  const m = /^oklch\(([\d.]+) ([\d.]+) ([\d.]+)\)$/.exec(css);
  if (!m) throw new Error(`not an oklch() colour: ${css}`);
  return { l: Number(m[1]), c: Number(m[2]), h: Number(m[3]) };
}

const hueDist = (a: number, b: number) => Math.min(Math.abs(a - b), 360 - Math.abs(a - b));

describe("hexToOklch", () => {
  it("matches the reference OKLCH values of pure colours", () => {
    // Reference values from the OKLab definition (CSS Color 4): red is oklch(0.628 0.258 29.2).
    const red = hexToOklch("#ff0000")!;
    expect(red.l).toBeCloseTo(0.628, 3);
    expect(red.c).toBeCloseTo(0.2577, 3);
    expect(red.h).toBeCloseTo(29.23, 1);
    const blue = hexToOklch("0000ff")!;
    expect(blue.l).toBeCloseTo(0.452, 3);
    expect(blue.h).toBeCloseTo(264.05, 1);
  });

  it("gives white full lightness and greys no chroma", () => {
    const white = hexToOklch("#FFFFFF")!;
    expect(white.l).toBeCloseTo(1, 3);
    expect(white.c).toBeLessThan(0.001);
    expect(hexToOklch("#000000")!.l).toBeCloseTo(0, 5);
    expect(hexToOklch("#808080")!.c).toBeLessThan(0.001);
  });

  it("rejects anything but six hex digits", () => {
    for (const bad of ["", "#fff", "#12345", "#1234567", "red", "#gg0000"]) expect(hexToOklch(bad), bad).toBeNull();
  });
});

describe("sceneColors", () => {
  const warm = sceneColors();

  it("has a warm default scene without a book (orange to yellow hues)", () => {
    for (const p of PARTS) {
      const h = parse(warm[p]).h;
      expect(h, p).toBeGreaterThanOrEqual(30);
      expect(h, p).toBeLessThanOrEqual(90);
    }
    expect(new Set(PARTS.map((p) => parse(warm[p]).h)).size).toBe(1);
    expect(sceneColors([])).toEqual(warm);
  });

  it("keeps the warm default for grey and near-white covers", () => {
    expect(sceneColors(["#808080", "#f4f4f4", "#202020"])).toEqual(warm);
  });

  it("gives every part the hue of a single vivid cover colour, at the scene's own lightness", () => {
    const blue = hexToOklch("#2050c0")!;
    const s: SceneColors = sceneColors(["#2050c0"]);
    for (const p of PARTS) {
      const c = parse(s[p]);
      expect(hueDist(c.h, blue.h), p).toBeLessThan(0.2);
      expect(c.l, p).toBeCloseTo(parse(warm[p]).l, 3);
    }
  });

  it("mutes the colour: no part is as colourful as the cover", () => {
    const src = hexToOklch("#e03020")!;
    const s = sceneColors(["#e03020"]);
    for (const p of PARTS) expect(parse(s[p]).c, p).toBeLessThan(src.c * 0.8);
  });

  it("takes every hue from the palette when there are several colours", () => {
    const pal = ["#c03030", "#30a040", "#3050c0"];
    const hues = pal.map((x) => hexToOklch(x)!.h);
    const s = sceneColors(pal);
    for (const p of PARTS) {
      const h = parse(s[p]).h;
      expect(Math.min(...hues.map((x) => hueDist(x, h))), p).toBeLessThan(0.2);
    }
    // More than one of the palette's hues is used.
    expect(new Set(PARTS.map((p) => Math.round(parse(s[p]).h))).size).toBeGreaterThan(1);
  });

  it("ignores the greys in a palette and uses its colours", () => {
    const green = hexToOklch("#30a040")!;
    const s = sceneColors(["#f0f0f0", "#30a040", "#101010"]);
    for (const p of PARTS) expect(hueDist(parse(s[p]).h, green.h), p).toBeLessThan(0.2);
  });

  it("uses the cover colour when there is no palette yet", () => {
    expect(sceneColors(undefined, "#2050c0")).toEqual(sceneColors(["#2050c0"]));
    expect(sceneColors([], "#2050c0")).toEqual(sceneColors(["#2050c0"]));
  });

  it("keeps the usual sun for a dull cover and tints it after a vivid one", () => {
    expect(sceneColors(["#8a7f74"]).sun).toBe(warm.sun);
    const vivid = sceneColors(["#e03020"]);
    expect(vivid.sun).not.toBe(warm.sun);
    expect(hueDist(parse(vivid.sun).h, hexToOklch("#e03020")!.h)).toBeLessThan(0.2);
  });
});
