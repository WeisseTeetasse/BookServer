// Global search (feat/search). Keys start with "books" so `library` events
// refresh open results like every other book list.
import { keepPreviousData, useInfiniteQuery, useQuery, type InfiniteData } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import type { components } from "./schema";

export type SearchResult = components["schemas"]["SearchResult"];
export type SearchGroup = components["schemas"]["SearchGroup"];
export type SearchHit = components["schemas"]["SearchHit"];
export type SearchKind = components["schemas"]["SearchKind"];
export type SettingInfo = components["schemas"]["SettingInfo"];
export type TextSearchResult = components["schemas"]["TextSearchResult"];
export type TextSearchBook = components["schemas"]["TextSearchBook"];
export type TextSnippet = components["schemas"]["TextSnippet"];
export type BookTextSearchResult = components["schemas"]["BookTextSearchResult"];

export const searchKeys = {
  all: (q: string, kind?: SearchKind, limit?: number) => ["books", "search", q, kind ?? "", limit ?? 0] as const,
  text: (q: string) => ["books", "textsearch", q] as const,
  book: (id: number, q: string) => ["books", "textsearch", "book", id, q] as const,
};

/** Everything by name: books, authors, series, shelves, statuses, settings. */
export function useSearch(q: string, opts: { kind?: SearchKind; limit?: number } = {}) {
  const t = q.trim();
  return useQuery({
    queryKey: searchKeys.all(t, opts.kind, opts.limit),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET("/search", { params: { query: { q: t, kind: opts.kind, limit: opts.limit } }, signal })),
    enabled: t !== "",
    placeholderData: keepPreviousData,
    staleTime: 15_000,
  });
}

/** Books asked for at a time. */
const TEXT_PAGE = 30;

/** The pages loaded so far as one result. A book that moved between pages (the index grew meanwhile) counts once. */
function joinPages({ pages }: InfiniteData<TextSearchResult>) {
  const last = pages[pages.length - 1];
  const items = new Map<number, TextSearchBook>();
  for (const it of pages.flatMap((p) => p.items)) if (!items.has(it.book.id)) items.set(it.book.id, it);
  return { query: last.query, total: last.total, index: last.index, items: [...items.values()] };
}

/** Inside the text of every book, best first; `fetchNextPage` adds the next books. Every text starts at its first page. */
export function useTextSearch(q: string, enabled = true) {
  const t = q.trim();
  return useInfiniteQuery({
    queryKey: searchKeys.text(t),
    queryFn: async ({ signal, pageParam }) =>
      unwrap(await api.GET("/search/text", { params: { query: { q: t, limit: TEXT_PAGE, offset: pageParam } }, signal })),
    initialPageParam: 0,
    getNextPageParam: (p) => (p.offset + TEXT_PAGE < p.total ? p.offset + TEXT_PAGE : undefined),
    select: joinPages,
    enabled: enabled && t !== "",
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  });
}

/** Inside one book. */
export function useBookTextSearch(bookId: number, q: string) {
  const t = q.trim();
  return useQuery({
    queryKey: searchKeys.book(bookId, t),
    queryFn: async ({ signal }) =>
      unwrap(
        await api.GET("/books/{bookId}/text-search", {
          params: { path: { bookId }, query: { q: t, limit: 300 } },
          signal,
        }),
      ),
    enabled: t !== "",
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  });
}
