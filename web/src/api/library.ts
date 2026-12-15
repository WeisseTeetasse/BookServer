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
import { create } from "zustand";
import { API_ORIGIN, api, unwrap, type Book, type BookPage, type BookSummary, type Job } from "./client";
import type { components } from "./schema";
import { keys } from "./keys";
import { upsertJob } from "./events";

export type ReadingStatus = components["schemas"]["ReadingStatus"];
export type AuthorSummary = components["schemas"]["AuthorSummary"];
export type SeriesSummary = components["schemas"]["SeriesSummary"];
export type CoverRef = components["schemas"]["CoverRef"];
export type LibraryCounts = components["schemas"]["LibraryCounts"];
export type ReadingStateUpdate = components["schemas"]["ReadingStateUpdate"];

export type BookSort = "added" | "title" | "author" | "series" | "published";
export type GroupSort = "name" | "books" | "added";

/** Filters of a book list. Same names as the listBooks query parameters. */
export type BookFilter = {
  q?: string;
  sort?: BookSort;
  order?: "asc" | "desc";
  status?: ReadingStatus;
  authorId?: number;
  seriesId?: number;
};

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

  return {
    total,
    at,
    isPending: first.isPending,
    isPlaceholder: first.isPlaceholderData,
    isError: first.isError,
    error: first.error,
  };
}

export function useLibraryCounts(f: { q?: string; authorId?: number; seriesId?: number }) {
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
export function useBook(id: number) {
  const qc = useQueryClient();
  return useQuery({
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
 * Changes status, progress or rating. The screen updates at once with what
 * was sent; the server's answer (which applies its rules, e.g. "read" sets
 * progress to 100 %) replaces it a moment later.
 */
export function useUpdateReading(id: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: ["reading", id],
    mutationFn: async (body: ReadingStateUpdate) =>
      unwrap(await api.PATCH("/books/{bookId}/reading", { params: { path: { bookId: id } }, body })),
    onMutate: async (body) => {
      await qc.cancelQueries({ queryKey: keys.book(id) });
      const prev = qc.getQueryData<Book>(keys.book(id));
      const patch = (b: BookSummary): BookSummary => ({
        ...b,
        ...(body.status ? { status: body.status } : {}),
        ...(body.progress !== undefined ? { progress: body.progress } : {}),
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
    onSuccess: (book) => qc.setQueryData(keys.book(id), book),
  });
}

// ---- uploads ----
// The browser sends the files to POST /api/uploads (owned by the import
// feature). Upload progress is the browser's own; once the server has the
// files it answers with the import job, which the job tray then follows.

export type Upload = {
  id: number;
  names: string[];
  bytes: number;
  sent: number;
  state: "sending" | "done" | "failed";
  error?: string;
  job?: Job;
};

type UploadState = {
  uploads: Upload[];
  set: (id: number, u: Partial<Upload>) => void;
  add: (u: Upload) => void;
  dismiss: (id: number) => void;
};

export const useUploads = create<UploadState>((set) => ({
  uploads: [],
  set: (id, u) => set((s) => ({ uploads: s.uploads.map((x) => (x.id === id ? { ...x, ...u } : x)) })),
  add: (u) => set((s) => ({ uploads: [...s.uploads, u] })),
  dismiss: (id) => set((s) => ({ uploads: s.uploads.filter((x) => x.id !== id) })),
}));

let uploadSeq = 0;

export function isBookFile(f: File) {
  return /\.(epub|kepub)$/i.test(f.name) || f.type === "application/epub+zip";
}

/** Sends files to the server in the background. Returns at once. */
export function uploadBooks(qc: QueryClient, files: File[]) {
  if (files.length === 0) return;
  const id = ++uploadSeq;
  const bytes = files.reduce((s, f) => s + f.size, 0);
  const store = useUploads.getState();
  store.add({ id, names: files.map((f) => f.name), bytes, sent: 0, state: "sending" });

  const form = new FormData();
  files.forEach((f) => form.append("files", f, f.name));
  const xhr = new XMLHttpRequest();
  xhr.open("POST", `${API_ORIGIN}/api/uploads`);
  xhr.upload.onprogress = (e) => useUploads.getState().set(id, { sent: e.loaded });
  xhr.onload = () => {
    let body: unknown;
    try {
      body = JSON.parse(xhr.responseText);
    } catch {
      body = undefined;
    }
    if (xhr.status >= 200 && xhr.status < 300 && body && typeof body === "object" && "id" in body) {
      const job = body as Job;
      upsertJob(qc, job);
      useUploads.getState().set(id, { state: "done", sent: bytes, job });
      window.setTimeout(() => useUploads.getState().dismiss(id), 4000);
    } else {
      const msg =
        (body as { error?: string } | undefined)?.error ??
        (xhr.status === 404 ? "The server cannot import books yet" : `${xhr.status} ${xhr.statusText}`);
      useUploads.getState().set(id, { state: "failed", error: msg });
    }
  };
  xhr.onerror = () => useUploads.getState().set(id, { state: "failed", error: "Could not reach the server" });
  xhr.send(form);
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
