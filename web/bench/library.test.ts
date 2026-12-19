// The benchmark's made-up library answers like the API does, and its
// arithmetic is right: wrong numbers here would look like a real result.
import { describe, expect, it } from "vitest";
import type { components } from "../src/api/schema";
import { answer, COVERS, median, quantile, spread } from "./library";

type Books = components["schemas"]["BookPage"];
type Authors = { items: components["schemas"]["AuthorSummary"][] };
const get = (path: string, authors = 300) => answer(new URL(path, "http://bench"), authors);

describe("the made-up library", () => {
  it("has two books and two covers per author, and counts that agree with them", () => {
    const { items } = get("/api/authors") as Authors;
    expect(items).toHaveLength(300);
    expect(new Set(items.map((a) => a.id)).size).toBe(300);
    expect(items.every((a) => a.bookCount === 2 && a.covers.length === 2)).toBe(true);

    const books = [0, 120, 240, 360, 480].flatMap((o) => (get(`/api/books?offset=${o}&limit=120`) as Books).items);
    expect(new Set(books.map((b) => b.id)).size).toBe(600);
    const counts = get("/api/library/counts") as components["schemas"]["LibraryCounts"];
    expect(counts.total).toBe(600);
    expect(counts.status.read).toBe(books.filter((b) => b.status === "read").length);
    expect(items.reduce((n, a) => n + a.readCount, 0)).toBe(counts.status.read);

    const last = items[299];
    expect(books.filter((b) => b.authors[0].id === last.id).map((b) => b.id)).toEqual(last.covers.map((c) => c.bookId));
  });

  it("ends the last page where the library ends", () => {
    const page = get("/api/books?offset=2900&limit=120", 1500) as Books;
    expect([page.items.length, page.total, page.offset]).toEqual([100, 3000, 2900]);
  });

  it("only names covers the benchmark has", () => {
    for (const b of (get("/api/books?offset=0&limit=120") as Books).items) {
      const n = Number(/^\/api\/covers\/(\d+)$/.exec(b.coverUrl!)![1]);
      expect(n).toBeLessThan(COVERS);
    }
  });

  it("tells an unset preference from a request it does not know", () => {
    expect(get("/api/prefs/web.home.layout")).toBeNull();
    expect(get("/api/something/new")).toBeUndefined();
  });
});

describe("the arithmetic", () => {
  it("takes the middle value, or the mean of the middle two, in number order", () => {
    expect(median([100, 9, 20])).toBe(20);
    expect(median([4, 1, 3, 10])).toBe(3.5);
  });

  it("takes quantiles by nearest rank", () => {
    const to20 = Array.from({ length: 20 }, (_, i) => 20 - i);
    expect(quantile(to20, 0.95)).toBe(19);
    expect(quantile(to20, 1)).toBe(20);
    expect(quantile([7], 0.5)).toBe(7);
  });

  it("refuses to make a number out of nothing", () => {
    expect(() => median([])).toThrow();
    expect(() => quantile([], 0.5)).toThrow();
  });

  it("shows the median with the fastest and slowest run", () => {
    expect(spread([120.4, 99.6, 140])).toBe("120 (100 to 140)");
  });
});
