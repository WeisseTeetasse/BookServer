// The widget list matches docs/widgets.md: the chosen types (never renamed), multi and bottom widgets, their settings, the max option.
import { describe, expect, it } from "vitest";
import { widgetDefs, widgetList } from "./registry";
import { maxOpt } from "./types";

// From the table in docs/widgets.md "The widgets".
const DOC_TYPES = [
  "nowreading",
  "hclist",
  "recent",
  "stats",
  "goals",
  "streak",
  "review",
  "uploads",
  "rediscover",
  "onthisday",
  "year",
  "highlights",
  "library",
  "shelf",
  "activity",
  "glance",
];

describe("widget registry", () => {
  it("holds exactly the widgets of the docs, each type once", () => {
    const types = widgetList.map((d) => d.type);
    expect(new Set(types).size).toBe(types.length);
    expect([...types].sort()).toEqual([...DOC_TYPES].sort());
    expect(types).not.toContain("upnext"); // renamed to hclist
  });

  it("finds each definition by its type", () => {
    for (const d of widgetList) expect(widgetDefs[d.type]).toBe(d);
  });

  it("gives every widget a name, a line for the tray, an icon and a component", () => {
    for (const d of widgetList) {
      expect(d.name.trim(), d.type).not.toBe("");
      expect(d.desc.trim(), d.type).not.toBe("");
      expect(d.icon, d.type).toBeTruthy();
      expect(d.Component, d.type).toBeTruthy();
    }
  });

  it("allows several Hardcover list and Stats widgets on one board", () => {
    expect(widgetDefs.hclist.multi).toBe(true);
    expect(widgetDefs.stats.multi).toBe(true);
  });

  it("puts only the library after the grid, full width", () => {
    expect(widgetList.filter((d) => d.place === "bottom").map((d) => d.type)).toEqual(["library"]);
  });

  it("offers a max-items setting on the widgets that show a row of books or quotes", () => {
    for (const t of ["recent", "hclist", "highlights"]) expect(widgetDefs[t].max, t).toBeDefined();
  });

  it("offers the documented choices", () => {
    const values = (type: string, key: string) =>
      widgetDefs[type].choices?.find((c) => c.key === key)?.choices.map((c) => c.value);
    expect(values("rediscover", "count")).toEqual(["1", "3", "5"]);
    expect(values("onthisday", "yearsAgo")).toEqual(["1", "2", "3", "5", "10"]);
    expect(values("year", "which")).toEqual(["this", "last"]);
    expect(values("highlights", "mode")).toEqual(["quote", "latest", "reading", "stats"]);
    expect(widgetDefs.highlights.defaults?.mode).toBe("quote");
  });
});

describe("maxOpt", () => {
  it("reads a positive whole number, and 0 (as many as fit) for anything else", () => {
    expect(maxOpt({ max: 6 })).toBe(6);
    expect(maxOpt({ max: "4" })).toBe(4);
    expect(maxOpt({ max: 2.7 })).toBe(2);
    expect(maxOpt({})).toBe(0);
    expect(maxOpt({ max: "" })).toBe(0);
    expect(maxOpt({ max: -3 })).toBe(0);
    expect(maxOpt({ max: "lots" })).toBe(0);
  });
});
