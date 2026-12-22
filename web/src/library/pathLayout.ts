// Lays out one author's books grouped by series (see SeriesPath.tsx): which
// books belong together, how large a cover is, and which groups share a row.
import type { BookSummary } from "../api/client";
import { gridColumns } from "./VirtualGrid";

export type SeriesGroup = {
  /** The series, or null for the books that belong to none. */
  id: number | null;
  name: string;
  books: BookSummary[];
};

/** A group's books on one row: all of them, or a part of a group too long for a row. */
export type Run = {
  group: SeriesGroup;
  books: BookSummary[];
  /** The group begins with this run / ends with it. */
  start: boolean;
  end: boolean;
};

export type PathSize = {
  /** The most books a row holds, and the width of each cover. */
  cols: number;
  tile: number;
  /** Space between the books of a group, and between groups. */
  gap: number;
  groupGap: number;
};

/** Groups the books by series, in the order the list has them. */
export function groupBySeries(books: BookSummary[]): SeriesGroup[] {
  const groups = new Map<number | null, SeriesGroup>();
  for (const b of books) {
    const id = b.series?.id ?? null;
    let g = groups.get(id);
    if (!g) groups.set(id, (g = { id, name: b.series?.name ?? "Standalone", books: [] }));
    g.books.push(b);
  }
  return [...groups.values()];
}

/**
 * Cover size for a page `width` wide. It depends on the width only, never on
 * the books, so a filter does not resize the covers. A full row of trilogies
 * (the most common series) uses the whole width.
 */
export function pathSize(width: number): PathSize {
  const narrow = width < 560;
  const gap = narrow ? 14 : 18;
  const groupGap = narrow ? 28 : 48;
  const min = narrow ? 100 : width < 1100 ? 128 : 140;
  // Try the most columns the covers alone allow, then fewer until the wider
  // gaps between trilogies fit too.
  let cols = gridColumns(width, min, gap, 2).cols;
  const tileAt = (n: number) => {
    const breaks = Math.ceil(n / 3) - 1;
    return (width - breaks * groupGap - (n - 1 - breaks) * gap) / n;
  };
  while (cols > 2 && tileAt(cols) < min) cols--;
  return { cols, tile: Math.max(1, tileAt(cols)), gap, groupGap };
}

export const runWidth = (n: number, s: PathSize) => n * s.tile + (n - 1) * s.gap;

/**
 * Puts the groups on rows, in order. A group that fits on one row is never
 * broken; a longer one starts on a new row and runs on over the next ones.
 */
export function packRows(groups: SeriesGroup[], width: number, s: PathSize): Run[][] {
  const rows: Run[][] = [];
  let row: Run[] = [];
  let used = 0;
  const flush = () => {
    if (row.length) rows.push(row);
    row = [];
    used = 0;
  };
  for (const group of groups) {
    for (let i = 0; i < group.books.length; i += s.cols) {
      const books = group.books.slice(i, i + s.cols);
      const w = runWidth(books.length, s);
      // Half a pixel of slack: the sizes are fractions.
      const whole = group.books.length <= s.cols;
      if (row.length && (!whole || used + s.groupGap + w > width + 0.5)) flush();
      used += (row.length ? s.groupGap : 0) + w;
      row.push({ group, books, start: i === 0, end: i + books.length >= group.books.length });
    }
  }
  flush();
  return rows;
}

/** Muted accents, dark enough for text on the paper background. */
const COLORS = ["#7a5f43", "#40577a", "#45554e", "#8a2a22", "#5d4a78", "#2f6468", "#8a5a1f", "#7a3f5a", "#3f6b3a", "#96502e", "#4a5fa0"];

/** A series keeps its colour whatever else is on the page. */
export const seriesColor = (id: number | null) => (id === null ? "#6b6557" : COLORS[id % COLORS.length]);
