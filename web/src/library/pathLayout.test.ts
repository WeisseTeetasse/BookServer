// How an author's books are grouped by series and put on rows.
import { describe, expect, it } from "vitest";
import { groupBySeries, packRows, pathSize, runWidth, seriesColor, type SeriesGroup } from "./pathLayout";
import { book } from "../test/data";

const inSeries = (id: number, n: number) =>
  Array.from({ length: n }, (_, i) => book({ series: { id, name: `S${id}`, index: i + 1 } }));
const groups = (...sizes: number[]): SeriesGroup[] => sizes.flatMap((n, i) => groupBySeries(inSeries(i + 1, n)));
/** Rows as text: "1x3 2x3" is three books of series 1, then three of series 2. */
const shape = (rows: ReturnType<typeof packRows>) => rows.map((r) => r.map((run) => `${run.group.id}x${run.books.length}`).join(" "));

describe("groupBySeries", () => {
  it("keeps the list's order and puts books without a series together", () => {
    const g = groupBySeries([...inSeries(5, 2), ...inSeries(2, 1), book(), book()]);
    expect(g.map((x) => [x.id, x.name, x.books.length])).toEqual([
      [5, "S5", 2],
      [2, "S2", 1],
      [null, "Standalone", 2],
    ]);
  });
  it("tells two series of the same name apart", () => {
    const g = groupBySeries([book({ series: { id: 1, name: "Saga", index: 1 } }), book({ series: { id: 2, name: "Saga", index: 1 } })]);
    expect(g).toHaveLength(2);
  });
});

describe("pathSize", () => {
  it.each([320, 350, 700, 1000, 1200, 1520, 2480, 3760])("a full row of trilogies uses the whole width at %i px", (w) => {
    const s = pathSize(w);
    const breaks = Math.ceil(s.cols / 3) - 1;
    const used = s.cols * s.tile + (s.cols - 1 - breaks) * s.gap + breaks * s.groupGap;
    expect(used).toBeCloseTo(w, 5);
    expect(s.cols).toBeGreaterThanOrEqual(2);
    expect(s.tile).toBeGreaterThanOrEqual(100);
  });
  it("has no broken sizes before the page is measured", () => {
    expect(pathSize(0).tile).toBeGreaterThan(0);
  });
});

describe("packRows", () => {
  const w = 1520;
  const s = pathSize(w); // 9 books a row
  it("lets series share a row while they fit, and never breaks one that fits on a row", () => {
    expect(s.cols).toBe(9);
    expect(shape(packRows(groups(3, 3, 3, 5, 2), w, s))).toEqual(["1x3 2x3 3x3", "4x5 5x2"]);
    expect(shape(packRows(groups(5, 5), w, s))).toEqual(["1x5", "2x5"]);
  });
  it("breaks a series longer than a row, starting on its own row; the next one may follow its end", () => {
    const rows = packRows(groups(2, 20, 3), w, s);
    expect(shape(rows)).toEqual(["1x2", "2x9", "2x9", "2x2 3x3"]);
    expect(rows.flat().filter((r) => r.group.id === 2).map((r) => [r.start, r.end])).toEqual([
      [true, false],
      [false, false],
      [false, true],
    ]);
  });
  it("keeps every row within the page and every book once, at any width", () => {
    for (const width of [320, 390, 760, 1100, 1520, 2480]) {
      const size = pathSize(width);
      const g = groups(1, 1, 1, 1, 7, 2, 3, 14, 1, 4);
      const rows = packRows(g, width, size);
      for (const r of rows) {
        const used = r.reduce((sum, run) => sum + runWidth(run.books.length, size), 0) + (r.length - 1) * size.groupGap;
        expect(used).toBeLessThanOrEqual(width + 0.5);
      }
      expect(rows.flat().flatMap((r) => r.books)).toEqual(g.flatMap((x) => x.books));
    }
  });
});

it("a series has one colour, whichever books are shown", () => {
  expect(seriesColor(12)).toBe(seriesColor(12));
  expect(seriesColor(1)).not.toBe(seriesColor(2));
  expect(seriesColor(null)).toMatch(/^#/);
});
