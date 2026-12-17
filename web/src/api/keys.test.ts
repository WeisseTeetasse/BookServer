// Query keys: the prefixes the event stream refreshes (docs/widgets.md "Live refresh") hold the keys the hooks use.
import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { keys } from "./keys";
import { homeKeys } from "./home";
import { searchKeys } from "./search";
import { skeys } from "./shelves";

/** True when TanStack Query treats `key` as under `prefix` (what invalidateQueries({queryKey: prefix}) hits). */
function under(prefix: readonly unknown[], key: readonly unknown[]) {
  const qc = new QueryClient();
  qc.setQueryData(key, 1);
  return qc.getQueryCache().findAll({ queryKey: prefix }).length === 1;
}

describe("query keys", () => {
  it("puts every book list, book, shelf, search and home widget key under ['books'] (refreshed by library events)", () => {
    for (const k of [
      keys.booksList({ q: "x" }),
      keys.book(7),
      skeys.list,
      skeys.one(3),
      skeys.ofBook(7),
      searchKeys.all("dune"),
      searchKeys.text("sand"),
      homeKeys.reading,
      homeKeys.listSources,
      homeKeys.homeList("", 6),
      homeKeys.rediscover(3, 0),
      homeKeys.onThisDay(1),
      homeKeys.finished(2026),
    ]) {
      expect(under(keys.books, k), JSON.stringify(k)).toBe(true);
    }
  });

  it("puts every home widget key under ['books', 'home'] or ['hardcover'] so hardcover events refresh them", () => {
    for (const k of [homeKeys.reading, homeKeys.listSources, homeKeys.homeList("list:1", 4), homeKeys.rediscover(1, 0)]) {
      expect(under(["books", "home"], k), JSON.stringify(k)).toBe(true);
    }
    for (const k of [homeKeys.hcLists, homeKeys.hcList(5), keys.hcMatch(7), keys.hcMetadata]) {
      expect(under(keys.hardcover, k), JSON.stringify(k)).toBe(true);
    }
  });

  it("keeps a single book apart from book lists and from other books", () => {
    expect(under(["books", "list"], keys.book(1))).toBe(false);
    expect(under(keys.book(1), keys.book(2))).toBe(false);
  });

  it("keeps preferences out of every prefix an event refreshes for other reasons", () => {
    for (const p of [keys.books, keys.hardcover, keys.kobo, keys.highlights, keys.logs, keys.review, keys.jobs]) {
      expect(under(p, keys.pref("web.home.layout")), JSON.stringify(p)).toBe(false);
    }
  });
});
