// Data hooks for the library views (cover grid, authors, series, book page,
// reading state, uploads). Every key starts with "books", so the event
// stream's `library` handler refreshes all of them without knowing they exist.
import { useCallback, useMemo, useSyncExternalStore } from "react";
import {
  keepPreviousData,
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import { api, unwrap, type Book, type BookPage, type BookSummary } from "./client";
import type { components } from "./schema";
import { keys } from "./keys";
import { failed, useShownHere, type Inline } from "./queryClient";

export type ReadingStatus = components["schemas"]["ReadingStatus"];
export type AuthorSummary = components["schemas"]["AuthorSummary"];
export type SeriesSummary = components["schemas"]["SeriesSummary"];
export type CoverRef = components["schemas"]["CoverRef"];
export type LibraryCounts = components["schemas"]["LibraryCounts"];
export type ReadingStateUpdate = components["schemas"]["ReadingStateUpdate"];

export type BookSort = "added" | "title" | "author" | "series" | "published" | "shelf" | "random";
export type GroupSort = "name" | "books" | "added";

/** Filters of a book list. Same names as the listBooks query parameters. */
export type BookFilter = {
  q?: string;
  sort?: BookSort;
  order?: "asc" | "desc";
  /** Which shuffle `sort: "random"` shows (see library/shuffle.ts). */
  seed?: number;
  status?: ReadingStatus;
  authorId?: number;
  seriesId?: number;
  shelfId?: number;
  minRating?: number;
  language?: string;
  addedWithinDays?: number;
  hardcoverListId?: number;
};

/** The filters of a book list without status and sort (what counts and smart shelves take). */
export type CountFilter = Omit<BookFilter, "sort" | "order" | "seed" | "status">;

const lkeys = {
  page: (f: BookFilter, offset: number, limit: number) => [...keys.booksList({ ...f, offset, limit })] as const,
  counts: (f: object) => ["books", "counts", f] as const,
  authors: (p: object) => ["books", "authors", p] as const,
  author: (id: number) => ["books", "author", id] as const,
  seriesList: (p: object) => ["books", "series", p] as const,
  series: (id: number) => ["books", "seriesOne", id] as const,
};

/** Books are fetched in pages of this size, as the grid scrolls to them. */
export const PAGE_SIZE = 120;

async function fetchPage(f: BookFilter, offset: number, limit: number): Promise<BookPage> {
  return unwrap(await api.GET("/books", { params: { query: { ...f, offset, limit } } }));
}

/**
 * A sparse window onto a (possibly huge) book list. The first page gives the
 * total; other pages load when `visible` reaches them. `at(i)` returns the
 * book at index i, or undefined while its page is still loading.
 */
export function useBookWindow(filter: BookFilter, visible: [number, number]) {
  const first = useQuery({
    queryKey: lkeys.page(filter, 0, PAGE_SIZE),
    queryFn: () => fetchPage(filter, 0, PAGE_SIZE),
    placeholderData: keepPreviousData,
  });
  const total = first.data?.total ?? 0;

  const [from, to] = visible;
  const pageNums = useMemo(() => {
    if (!total) return [];
    const last = Math.min(Math.floor(Math.max(to, 0) / PAGE_SIZE), Math.floor((total - 1) / PAGE_SIZE));
    const out: number[] = [];
    for (let p = Math.max(1, Math.floor(Math.max(from, 0) / PAGE_SIZE)); p <= last; p++) out.push(p);
    return out;
  }, [from, to, total]);

  const pages = useQueries({
    queries: pageNums.map((p) => ({
      queryKey: lkeys.page(filter, p * PAGE_SIZE, PAGE_SIZE),
      queryFn: () => fetchPage(filter, p * PAGE_SIZE, PAGE_SIZE),
    })),
  });

  const qc = useQueryClient();
  const firstItems = first.data?.items;
  const loaded = pages.map((p) => p.dataUpdatedAt).join();
  const at = useCallback(
    (i: number): BookSummary | undefined => {
      const p = Math.floor(i / PAGE_SIZE);
      const page = p === 0 ? first.data : qc.getQueryData<BookPage>(lkeys.page(filter, p * PAGE_SIZE, PAGE_SIZE));
      return page?.items[i - p * PAGE_SIZE];
    },
    [firstItems, loaded, filter, qc],
  );

  /**
   * The books at indices from..to (inclusive), loading pages that are not in
   * the cache yet (a shift-click range or a drop next to a book that has
   * scrolled out of the window). Throws if a page fails to load.
   */
  const range = useCallback(
    async (from: number, to: number): Promise<BookSummary[]> => {
      const lo = Math.max(0, Math.min(from, to));
      const hi = Math.min(Math.max(from, to), total - 1);
      if (hi < lo) return [];
      const got = await Promise.all(
        Array.from({ length: Math.floor(hi / PAGE_SIZE) - Math.floor(lo / PAGE_SIZE) + 1 }, (_, k) => {
          const p = Math.floor(lo / PAGE_SIZE) + k;
          return qc.ensureQueryData({
            queryKey: lkeys.page(filter, p * PAGE_SIZE, PAGE_SIZE),
            queryFn: () => fetchPage(filter, p * PAGE_SIZE, PAGE_SIZE),
          });
        }),
      );
      const base = Math.floor(lo / PAGE_SIZE) * PAGE_SIZE;
      return got.flatMap((pg) => pg.items).slice(lo - base, hi - base + 1);
    },
    [filter, qc, total],
  );

  // Pages after the first that failed: their tiles say so and offer a retry
  // (instead of loading placeholders that never fill).
  const failedPages = new Set(pageNums.filter((_, k) => pages[k]?.isError));
  const retry = () => {
    if (first.isError) void first.refetch();
    pages.forEach((p) => p.isError && void p.refetch());
  };
  const failedAt = (i: number) => failedPages.has(Math.floor(i / PAGE_SIZE));

  return {
    total,
    at,
    range,
    failedAt,
    retry,
    isPending: first.isPending,
    isPlaceholder: first.isPlaceholderData,
    /** Nothing to show: the first page failed and no earlier answer is there. */
    failed: failed(first),
    error: first.error,
  };
}

export function useLibraryCounts(f: CountFilter) {
  return useQuery({
    queryKey: lkeys.counts(f),
    queryFn: async () => unwrap(await api.GET("/library/counts", { params: { query: f } })),
    placeholderData: keepPreviousData,
  });
}

export function useAuthors(p: { q?: string; sort?: GroupSort }) {
  return useQuery({
    queryKey: lkeys.authors(p),
    queryFn: async () => unwrap(await api.GET("/authors", { params: { query: p } })),
    placeholderData: keepPreviousData,
  });
}

export function useAuthor(id: number) {
  const qc = useQueryClient();
  return useQuery({
    queryKey: lkeys.author(id),
    queryFn: async () => unwrap(await api.GET("/authors/{authorId}", { params: { path: { authorId: id } } })),
    // Show the tile's data from the list at once, if we came from there.
    placeholderData: () => findInLists<AuthorSummary>(qc, ["books", "authors"], id),
  });
}

export function useSeriesList(p: { q?: string; sort?: GroupSort }) {
  return useQuery({
    queryKey: lkeys.seriesList(p),
    queryFn: async () => unwrap(await api.GET("/series", { params: { query: p } })),
    placeholderData: keepPreviousData,
  });
}

export function useSeries(id: number) {
  const qc = useQueryClient();
  return useQuery({
    queryKey: lkeys.series(id),
    queryFn: async () => unwrap(await api.GET("/series/{seriesId}", { params: { path: { seriesId: id } } })),
    placeholderData: () => findInLists<SeriesSummary>(qc, ["books", "series"], id),
  });
}

function findInLists<T extends { id: number }>(qc: QueryClient, prefix: readonly unknown[], id: number) {
  for (const [, data] of qc.getQueriesData<{ items: T[] }>({ queryKey: prefix })) {
    const hit = data?.items?.find((x) => x.id === id);
    if (hit) return hit;
  }
  return undefined;
}

/** One book. While it loads, shows what the grid already knows about it. */
export function useBook(id: number, enabled = true) {
  const qc = useQueryClient();
  return useQuery({
    enabled,
    queryKey: keys.book(id),
    queryFn: async () => unwrap(await api.GET("/books/{bookId}", { params: { path: { bookId: id } } })),
    placeholderData: () => {
      for (const [, page] of qc.getQueriesData<BookPage>({ queryKey: ["books", "list"] })) {
        const hit = page?.items?.find((b) => b.id === id);
        if (hit) return hit as Book;
      }
      return undefined;
    },
  });
}

/**
 * Changes status or rating (progress comes only from the Kobo). The screen
 * updates at once with what was sent; the server's answer (which applies its
 * rules, e.g. "read" sets progress to 100 %) replaces it a moment later.
 */
export function useUpdateReading(id: number, inline?: Inline) {
  const qc = useQueryClient();
  return useMutation({
    meta: {
      failed: (v: { rating?: number }) =>
        `${v.rating !== undefined ? "Your rating" : "The status"} of “${qc.getQueryData<Book>(keys.book(id))?.title ?? "the book"}” was not saved`,
      inline,
    },
    mutationKey: ["reading", id],
    mutationFn: async (body: Omit<ReadingStateUpdate, "progress">) =>
      unwrap(await api.PATCH("/books/{bookId}/reading", { params: { path: { bookId: id } }, body })),
    onMutate: async (body) => {
      await qc.cancelQueries({ queryKey: keys.book(id) });
      const prev = qc.getQueryData<Book>(keys.book(id));
      const patch = (b: BookSummary): BookSummary => ({
        ...b,
        ...(body.status ? { status: body.status } : {}),
        ...(body.rating !== undefined ? { rating: body.rating || undefined } : {}),
      });
      if (prev) qc.setQueryData<Book>(keys.book(id), patch(prev) as Book);
      qc.setQueriesData<BookPage>({ queryKey: ["books", "list"] }, (page) =>
        page && page.items.some((b) => b.id === id)
          ? { ...page, items: page.items.map((b) => (b.id === id ? patch(b) : b)) }
          : page,
      );
      return { prev };
    },
    onError: (_e, _b, ctx) => {
      if (ctx?.prev) qc.setQueryData(keys.book(id), ctx.prev);
      qc.invalidateQueries({ queryKey: keys.books });
    },
    onSuccess: (book) => {
      qc.setQueryData(keys.book(id), book);
      // Figures and the series row depend on the status (the library event
      // refreshes them too; this covers a stream that is down).
      qc.invalidateQueries({ queryKey: ["books", "bookpage"] });
    },
  });
}

// ---- uploads ----
// Sending files is the import feature's (api/uploads.ts, state/uploads.ts).
// Here only: which files count as books, and whether files are being
// dragged over the window.

export function isBookFile(f: File) {
  return /\.(epub|kepub)$/i.test(f.name) || f.type === "application/epub+zip";
}

/** True while the window is being dragged over with files. */
const dragListeners = new Set<() => void>();
let dragDepth = 0;
export function useWindowFileDrag(): boolean {
  return useSyncExternalStore(
    (cb) => {
      dragListeners.add(cb);
      return () => dragListeners.delete(cb);
    },
    () => dragDepth > 0,
  );
}
export function setDragDepth(fn: (d: number) => number) {
  dragDepth = Math.max(0, fn(dragDepth));
  dragListeners.forEach((l) => l());
}

/**
 * Deletes books for good (files, reading history, highlights). The server
 * publishes a library event; the review queue loses the books' items too.
 */
export function useDeleteBooks() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The books were not deleted", inline: useShownHere() },
    mutationFn: async (bookIds: number[]) => unwrap(await api.POST("/books/delete", { body: { bookIds } })).deleted,
    onSuccess: (deleted) => {
      for (const id of deleted) {
        for (const key of [keys.book(id), keys.bookStats(id), keys.bookRelated(id), keys.ownReview(id)]) {
          qc.removeQueries({ queryKey: key, exact: true });
        }
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: keys.books });
      qc.invalidateQueries({ queryKey: keys.review });
      qc.invalidateQueries({ queryKey: keys.highlights });
    },
  });
}
