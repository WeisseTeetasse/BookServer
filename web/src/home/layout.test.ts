// Home layout model: three widths (S/M/L = 4/8/12 of 12 columns), one row tall, cleanup of stored layouts (docs/widgets.md).
import { describe, expect, it } from "vitest";
import { COLS, DEFAULT_LAYOUT, ROW_SPAN, WIDTHS, defaultItems, fitSize, makeItem, normalize, snapW, stepW, packRows } from "./layout";
import { widgetDefs, widgetList } from "../widgets/registry";

const gridTypes = widgetList.filter((d) => d.place !== "bottom").map((d) => d.type);

describe("widths and height", () => {
  it("has small, medium and large as 4, 8 and 12 of 12 columns, and one row of 4 grid rows", () => {
    expect(COLS).toBe(12);
    expect(WIDTHS.map((w) => [w.short, w.w])).toEqual([
      ["S", 4],
      ["M", 8],
      ["L", 12],
    ]);
    expect(ROW_SPAN).toBe(4);
  });

  it("snaps any width to the nearest of the three", () => {
    for (const w of [1, 2, 3, 4, 5]) expect(snapW(w)).toBe(4);
    for (const w of [7, 8, 9]) expect(snapW(w)).toBe(8);
    for (const w of [11, 12, 20]) expect(snapW(w)).toBe(12);
  });

  it("steps one width at a time and stops at small and large", () => {
    expect(stepW(4, +1)).toBe(8);
    expect(stepW(8, +1)).toBe(12);
    expect(stepW(12, +1)).toBe(12);
    expect(stepW(12, -1)).toBe(8);
    expect(stepW(8, -1)).toBe(4);
    expect(stepW(4, -1)).toBe(4);
  });

  it("makes every grid widget one of the three widths and exactly one row tall, whatever size it asks for", () => {
    for (const type of gridTypes) {
      for (const [w, h] of [
        [1, 1],
        [7, 9],
        [12, 2],
        [3, 4],
      ]) {
        const s = fitSize(type, w, h);
        expect([4, 8, 12], `${type} ${w}x${h}`).toContain(s.w);
        expect(s.h, `${type} ${w}x${h}`).toBe(ROW_SPAN);
      }
      const item = makeItem(type);
      expect([4, 8, 12], type).toContain(item.w);
      expect(item.h, type).toBe(ROW_SPAN);
    }
  });

  it("keeps a bottom widget (the library) full width with its own height", () => {
    expect(widgetDefs.library.place).toBe("bottom");
    expect(fitSize("library", 4, 6)).toEqual({ w: 12, h: 6 });
    expect(fitSize("library", 8, 7)).toEqual({ w: 12, h: 7 });
  });
});

describe("normalize (loading a stored layout)", () => {
  it("returns an empty list for anything that is not a list", () => {
    expect(normalize(undefined)).toEqual([]);
    expect(normalize({ items: [] })).toEqual([]);
    expect(normalize("x")).toEqual([]);
  });

  it("drops widgets this UI does not know and entries that are not objects", () => {
    const out = normalize([null, 3, { id: "a", type: "nosuchwidget", w: 4, h: 4 }, { id: "b", type: "recent", w: 8, h: 4 }]);
    expect(out.map((i) => i.type)).toEqual(["recent"]);
    expect(out[0].id).toBe("b");
  });

  it("keeps the order, which is the placement order", () => {
    const out = normalize([
      { id: "1", type: "streak", w: 8, h: 4 },
      { id: "2", type: "goals", w: 4, h: 4 },
      { id: "3", type: "recent", w: 8, h: 4 },
    ]);
    expect(out.map((i) => i.id)).toEqual(["1", "2", "3"]);
  });

  it("snaps stored sizes to the three widths and one row", () => {
    const out = normalize([
      { id: "a", type: "recent", w: 7, h: 3 },
      { id: "b", type: "goals", w: 3, h: 2 },
      { id: "c", type: "streak", w: 12, h: 6 },
    ]);
    expect(out.map((i) => [i.w, i.h])).toEqual([
      [8, 4],
      [4, 4],
      [12, 4],
    ]);
  });

  it("shows a single-use widget only once but allows several of a multi widget", () => {
    expect(widgetDefs.goals.multi).toBeFalsy();
    expect(widgetDefs.hclist.multi).toBe(true);
    expect(widgetDefs.stats.multi).toBe(true);
    const out = normalize([
      { id: "g1", type: "goals", w: 4, h: 4 },
      { id: "g2", type: "goals", w: 4, h: 4 },
      { id: "h1", type: "hclist", w: 8, h: 4, opts: { source: "list:1" } },
      { id: "h2", type: "hclist", w: 8, h: 4, opts: { source: "list:2" } },
    ]);
    expect(out.map((i) => i.id)).toEqual(["g1", "h1", "h2"]);
    expect(out.filter((i) => i.type === "hclist").map((i) => i.opts?.source)).toEqual(["list:1", "list:2"]);
  });

  it("gives duplicate or missing ids a fresh unique id", () => {
    const out = normalize([
      { id: "same", type: "hclist", w: 8, h: 4 },
      { id: "same", type: "hclist", w: 8, h: 4 },
      { type: "recent", w: 8, h: 4 },
      { id: "", type: "goals", w: 4, h: 4 },
    ]);
    expect(out).toHaveLength(4);
    expect(out[0].id).toBe("same");
    const ids = out.map((i) => i.id);
    expect(new Set(ids).size).toBe(4);
    for (const id of ids) expect(id).toMatch(/\S/);
  });

  it("moves the old Up next widget over to the Hardcover list widget showing the same list", () => {
    const out = normalize([
      { id: "u1", type: "upnext", w: 6, h: 3, opts: { listId: 4242 } },
      { id: "u2", type: "upnext", w: 4, h: 3, opts: { listId: 0 } },
      { id: "u3", type: "upnext", w: 4, h: 3 },
    ]);
    expect(out.map((i) => i.type)).toEqual(["hclist", "hclist", "hclist"]);
    expect(out.map((i) => i.id)).toEqual(["u1", "u2", "u3"]);
    expect(out[0].opts?.source).toBe("list:4242");
    // Automatic (no list chosen) stays automatic.
    expect(out[1].opts?.source ?? "").toBe("");
    expect(out[2].opts?.source ?? "").toBe("");
  });

  it("moves the highlights widget's old count (3 or 5) to max quotes", () => {
    const out = normalize([
      { id: "a", type: "highlights", w: 8, h: 4, opts: { mode: "latest", count: 3 } },
      { id: "b", type: "highlights", w: 8, h: 4, opts: { mode: "reading", count: 5 } },
      { id: "c", type: "highlights", w: 8, h: 4, opts: { mode: "latest", max: 2 } },
    ]);
    expect(out.map((i) => i.opts?.max)).toEqual([3, 5, 2]);
    expect(out.map((i) => i.opts?.mode)).toEqual(["latest", "reading", "latest"]);
    expect(out[0].opts).not.toHaveProperty("count");
  });

  it("keeps each widget's own options", () => {
    const out = normalize([{ id: "a", type: "recent", w: 8, h: 4, opts: { max: 6 } }]);
    expect(out[0].opts).toEqual({ max: 6 });
  });
});

describe("default board", () => {
  it("holds the chosen set with the library last, and not the tray-only widgets", () => {
    const types = DEFAULT_LAYOUT.map((i) => i.type);
    expect(types.at(-1)).toBe("library");
    for (const t of ["nowreading", "hclist", "recent", "stats", "goals", "streak", "review", "uploads", "rediscover", "onthisday", "year", "highlights"]) {
      expect(types, t).toContain(t);
    }
    for (const t of ["shelf", "activity", "glance"]) expect(types, t).not.toContain(t);
  });

  it("loads as valid items: known types, unique ids, grid widgets in the three widths and one row", () => {
    const items = defaultItems();
    expect(items.map((i) => i.type)).toEqual(DEFAULT_LAYOUT.map((i) => i.type));
    expect(new Set(items.map((i) => i.id)).size).toBe(items.length);
    for (const i of items) {
      if (widgetDefs[i.type].place === "bottom") continue;
      expect([4, 8, 12], i.type).toContain(i.w);
      expect(i.h, i.type).toBe(4);
    }
  });
});

describe("packRows", () => {
  const W = { S: 4, M: 8, L: 12 };
  /** "S M" gives "S1:4 M2:8": width and place in the list, then the columns it gets. */
  const pack = (widths: string, cols = 12) =>
    packRows(widths.split(" ").map((k, i) => ({ id: `${k}${i + 1}`, w: W[k as keyof typeof W] })), cols)
      .map((x) => `${x.item.id}:${x.span}`)
      .join(" ");

  it.each([
    ["S S S", "S1:4 S2:4 S3:4"],
    ["M M", "M1:6 M2:6"],
    ["S M", "S1:4 M2:8"],
    ["M S", "M1:8 S2:4"],
    ["S S", "S1:6 S2:6"],
    ["S", "S1:12"],
    ["M", "M1:12"],
    ["L", "L1:12"],
    ["M M M", "M1:6 M2:6 M3:12"],
  ])("fills the rows of %s on 12 columns", (widths, want) => expect(pack(widths)).toBe(want));

  it("fills a row with a later widget when the next one is too wide", () => {
    expect(pack("S L M")).toBe("S1:4 M3:8 L2:12");
    expect(pack("S S M S")).toBe("S1:4 S2:4 S4:4 M3:12");
  });

  it("makes small half and the others whole on 6 columns, and everything whole on 2", () => {
    expect(pack("S S M L S", 6)).toBe("S1:3 S2:3 M3:6 L4:6 S5:6");
    expect(pack("S M S", 6)).toBe("S1:3 S3:3 M2:6");
    expect(pack("S M L", 2)).toBe("S1:2 M2:2 L3:2");
  });

  it("gives an empty board no rows and does not change the items", () => {
    expect(packRows([], 12)).toEqual([]);
    const items = [{ w: 4 }];
    expect(packRows(items, 12)[0].item).toBe(items[0]);
    expect(items).toEqual([{ w: 4 }]);
  });
});
