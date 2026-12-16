// Global search (feat/search). Keys start with "books" so `library` events
// refresh open results like every other book list.
import { keepPreviousData, useQuery } from "@tanstack/react-query";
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

/** Inside the text of every book. */
export function useTextSearch(q: string, enabled = true) {
  const t = q.trim();
  return useQuery({
    queryKey: searchKeys.text(t),
    queryFn: async ({ signal }) =>
      unwrap(await api.GET("/search/text", { params: { query: { q: t, limit: 30 } }, signal })),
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
