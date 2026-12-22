// Home layout model: three widths (S/M/L = 4/8/12 of 12 columns), one row tall, cleanup of stored layouts (docs/widgets.md).
import { describe, expect, it } from "vitest";
import { COLS, DEFAULT_LAYOUT, ROW_SPAN, WIDTHS, defaultItems, fitSize, makeItem, normalize, snapW, stepW, packRows, colsFor, minWidth, rowsFor } from "./layout";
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

  describe("with a minimum width", () => {
    const GAP = 18;
    /** Like pack, with "S*" a widget that needs `px` pixels, on a board `board` px wide. */
    const packPx = (widths: string, board: number, px = 880, cols = 12) => {
      const colW = (board - GAP * (cols - 1)) / cols;
      const items = widths.split(" ").map((k, i) => ({ id: `${k}${i + 1}`, w: W[k[0] as keyof typeof W], px: k.endsWith("*") ? px : 0 }));
      const tiles = packRows(items, cols, (x) => colsFor(x.px, cols, colW, GAP));
      for (const t of tiles.filter((x) => x.item.px && x.span < cols)) {
        expect(t.span * colW + (t.span - 1) * GAP, `${t.item.id} at ${board}`).toBeGreaterThanOrEqual(px);
      }
      return tiles.map((x) => `${x.item.id}:${x.span}`).join(" ");
    };

    it("counts the columns that are wide enough, gaps included, up to the whole board", () => {
      expect(colsFor(318, 12, 150, 18)).toBe(2); // exactly 150 + 18 + 150
      expect(colsFor(319, 12, 150, 18)).toBe(3);
      expect(colsFor(5000, 12, 150, 18)).toBe(12);
      expect(colsFor(0, 12, 150, 18)).toBe(0);
      expect(colsFor(880, 12, 0, 0)).toBe(0); // not measured yet
    });

    it.each([
      [2220, "M1:7 S*2:5"],
      [1850, "M1:6 S*2:6"],
      [1390, "M1:4 S*2:8"],
      [1050, "M1:12 S*2:12"], // 10 columns and a third do not fit in one row
    ])("gives a small widget the columns it needs next to a medium one at %i px", (board, want) =>
      expect(packPx("M S*", board)).toBe(want),
    );

    it("takes from the widest neighbour first and never below a third", () => {
      expect(packPx("S* S", 1390)).toBe("S*1:8 S2:4");
      expect(packPx("S* M", 1390)).toBe("S*1:8 M2:4");
      expect(packPx("M* M", 1390)).toBe("M*1:8 M2:4");
    });

    it("leaves a neighbour that does not fit any more to the next row, and lets a later one in", () => {
      expect(packPx("S* S S", 1850)).toBe("S*1:6 S2:6 S3:12");
      expect(packPx("S* L S", 1390)).toBe("S*1:8 S3:4 L2:12");
    });

    it("changes nothing where the widget has enough space already", () => {
      expect(packPx("M S*", 1850, 400)).toBe("M1:8 S*2:4");
      expect(packPx("S* S", 1850)).toBe("S*1:6 S2:6");
    });

    it("gives it the whole row on a 6 column board and no more than there is", () => {
      expect(packPx("S* S", 800, 880, 6)).toBe("S*1:6 S2:6");
      expect(packPx("S* S", 400, 880, 2)).toBe("S*1:2 S2:2");
    });
  });

  it("asks for a minimum only for Stats with more than four figures", () => {
    expect(minWidth({ type: "stats", opts: {} })).toBe(880);
    expect(minWidth({ type: "stats", opts: { author: false } })).toBe(880);
    expect(minWidth({ type: "stats", opts: { author: false, finish: false } })).toBe(0);
    expect(gridTypes.filter((type) => minWidth({ type }))).toEqual(["stats"]);
  });

  it("makes Stats taller where the board cannot give it its minimum, and nothing else", () => {
    const stats = (opts = {}) => ({ type: "stats", h: 4, opts });
    expect(rowsFor(stats(), 880)).toBe(4); // wide enough: one row, as everywhere
    expect(rowsFor(stats(), 0)).toBe(4); // not measured yet
    // Six figures two by two are three lines, eight are four: each needs more than one row.
    const six = rowsFor(stats(), 358);
    expect(six).toBeGreaterThan(4);
    expect(rowsFor(stats({ year: true, rating: true }), 358)).toBeGreaterThan(six);
    // Up to four figures fit in one row, two by two.
    expect(rowsFor(stats({ author: false, finish: false }), 358)).toBe(4);
    for (const type of gridTypes.filter((t) => t !== "stats")) expect(rowsFor({ type, h: 4 }, 300), type).toBe(4);
  });

  it("gives an empty board no rows and does not change the items", () => {
    expect(packRows([], 12)).toEqual([]);
    const items = [{ w: 4 }];
    expect(packRows(items, 12)[0].item).toBe(items[0]);
    expect(items).toEqual([{ w: 4 }]);
  });
});
