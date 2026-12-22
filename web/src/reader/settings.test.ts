import { describe, expect, it } from "vitest";
import { defaults, lookOf, readSettings, THEMES } from "./settings";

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

  it("asks the page engine for two pages only in a wide window, in the paper's colours", () => {
    const s = { ...defaults(1400), paper: "sepia" as const, font: "georgia" };
    expect(lookOf(s, 1001)).toMatchObject({ columns: 2, font: "Georgia", size: 19, colors: { page: THEMES.sepia.page, ink: THEMES.sepia.ink } });
    expect(lookOf(s, 1000).columns).toBe(1);
  });
});
