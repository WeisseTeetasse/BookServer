// Made-up library and the arithmetic of the Safari benchmark (bench/run.mjs).
// The benchmark times the web UI alone, so these answers stand in for the
// server: the same for every run, no database, no network, no real books.
import type { components } from "../src/api/schema";

type S = components["schemas"];

export const BOOKS_PER_AUTHOR = 2;
/** Different cover pictures; books share them in turn. */
export const COVERS = 48;

const COLORS = ["#7a3b2e", "#2e4a7a", "#3f6b4f", "#8a6d2f", "#5b3a73", "#2f6f78", "#a0522d", "#44505c"];
const coverUrl = (id: number) => `/api/covers/${id % COVERS}`;
const color = (id: number) => COLORS[id % COLORS.length];
const authorName = (id: number) => `Author ${id}`;

/** Book ids are 1..n; book b was written by author ceil(b / 2). */
function book(id: number): S["BookSummary"] {
  const a = Math.ceil(id / BOOKS_PER_AUTHOR);
  return {
    id,
    uuid: `00000000-0000-4000-8000-${String(id).padStart(12, "0")}`,
    title: `The Book With Number ${id}`,
    authors: [{ id: a, name: authorName(a) }],
    coverUrl: coverUrl(id),
    coverColor: color(id),
    status: id % 3 === 0 ? "read" : "want",
    addedAt: new Date(Date.UTC(2026, 0, 1) + id * 60_000).toISOString(),
  };
}

function author(id: number): S["AuthorSummary"] {
  const books = Array.from({ length: BOOKS_PER_AUTHOR }, (_, k) => book((id - 1) * BOOKS_PER_AUTHOR + k + 1));
  return {
    id,
    name: authorName(id),
    sortName: authorName(id),
    bookCount: books.length,
    readCount: books.filter((b) => b.status === "read").length,
    covers: books.map((b) => ({ bookId: b.id, url: b.coverUrl, color: b.coverColor })),
  };
}

/**
 * The answer to GET `url` for a library of `authors` authors. `null` is the
 * documented 404 of an unset preference; `undefined` means the benchmark has
 * no answer, which fails the run (the UI asks for something new: add it).
 */
export function answer(url: URL, authors: number): object | null | undefined {
  const p = url.pathname.replace(/^\/api/, "");
  const total = authors * BOOKS_PER_AUTHOR;
  if (p === "/authors") return { items: Array.from({ length: authors }, (_, i) => author(i + 1)) };
  if (p === "/books") {
    const offset = Number(url.searchParams.get("offset") ?? 0);
    const limit = Number(url.searchParams.get("limit") ?? 60);
    const n = Math.max(0, Math.min(limit, total - offset));
    return { items: Array.from({ length: n }, (_, i) => book(offset + i + 1)), total, offset } satisfies S["BookPage"];
  }
  if (p === "/library/counts") {
    const read = Math.floor(total / 3);
    return { total, status: { want: total - read, reading: 0, read, dnf: 0 } } satisfies S["LibraryCounts"];
  }
  const then = "2026-01-01T00:00:00Z";
  if (p === "/health") return { status: "ok", version: "bench", startedAt: then, time: then } satisfies S["Health"];
  if (p === "/review/counts") return { total: 0, byKind: {} } satisfies S["ReviewCounts"];
  if (p === "/jobs" || p === "/jobs/tasks" || p === "/shelves" || p === "/review") return { items: [], total: 0 };
  if (p.startsWith("/prefs/")) return null;
  return undefined;
}

/** The p-th quantile (0..1) of the values, by nearest rank. */
export function quantile(values: readonly number[], p: number): number {
  if (values.length === 0) throw new Error("no values");
  const s = [...values].sort((a, b) => a - b);
  return s[Math.max(0, Math.ceil(p * s.length) - 1)];
}

/** Middle value; the mean of the middle two when there is an even number. */
export function median(values: readonly number[]): number {
  if (values.length === 0) throw new Error("no values");
  const s = [...values].sort((a, b) => a - b);
  const m = s.length >> 1;
  return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
}

/** "120 (110 to 140)": the median of the runs, and the fastest and slowest run. */
export function spread(values: readonly number[]): string {
  const r = Math.round;
  return `${r(median(values))} (${r(Math.min(...values))} to ${r(Math.max(...values))})`;
}
