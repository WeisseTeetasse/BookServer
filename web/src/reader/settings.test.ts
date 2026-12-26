import { describe, expect, it } from "vitest";
import { columnsFor, defaults, lookOf, readSettings, type Settings, THEMES } from "./settings";

describe("settings", () => {
  it("starts light, with the book's font, smaller text on a phone", () => {
    expect(readSettings(null, 1400)).toEqual({ paper: "light", size: 19, font: "book", margin: "normal", lineHeight: 1.6, window: "book" });
    expect(readSettings(null, 390).size).toBe(18);
  });

  it("takes what was stored", () => {
    const own = { paper: "dark", size: 24, font: "charter", margin: "wide", lineHeight: 1.8, window: "full" };
    expect(readSettings(JSON.stringify(own), 390)).toEqual(own);
  });

  it("replaces what it does not know by the default", () => {
    const odd = { paper: "pink", size: 200, font: "comic", margin: "none", lineHeight: 3, window: "tab" };
    expect(readSettings(JSON.stringify(odd), 1400)).toEqual(defaults(1400));
    expect(readSettings("not json", 1400)).toEqual(defaults(1400));
  });

  it("asks the page engine for two pages only when they have room, in the paper's colours", () => {
    const s = { ...defaults(1400), paper: "sepia" as const, font: "georgia" };
    expect(lookOf(s, 1440)).toMatchObject({ columns: 2, font: "Georgia", size: 19, colors: { page: THEMES.sepia.page, ink: THEMES.sepia.ink } });
    // A Mac window made smaller: two pages of 18 em would be cramped.
    expect(lookOf(s, 1100).columns).toBe(1);
    expect(lookOf(s, 390).columns).toBe(1);
  });

  it("gives each of two pages lines of at least 22 em, by text size and margins", () => {
    const at = (size: number, margin: Settings["margin"]) => {
      let w = 400;
      while (columnsFor({ size, margin }, w) === 1) w++;
      return w;
    };
    // The smallest window with two pages, at the default size: an 11-inch iPad held sideways (1180) still has them.
    expect(at(19, "normal")).toBe(1180);
    expect(at(19, "narrow")).toBeLessThan(at(19, "normal"));
    expect(at(19, "wide")).toBeGreaterThan(at(19, "normal"));
    expect(at(24, "normal")).toBeGreaterThan(at(19, "normal"));
    expect(at(14, "normal")).toBeLessThan(1000);
    // Wider never goes back to one page.
    for (let w = at(19, "normal"); w < 3000; w += 13) expect(columnsFor({ size: 19, margin: "normal" }, w)).toBe(2);
  });
});
