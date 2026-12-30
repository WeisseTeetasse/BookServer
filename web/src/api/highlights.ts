// Highlights, notes and bookmarks from the Kobo (feat/highlights). Lists come
// from GET /api/highlights; the `highlights` event refetches them.
import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import { api, ApiError, unwrap } from "./client";
import { keys } from "./keys";
import type { components } from "./schema";
import { useShownHere } from "./queryClient";
import { statsKey } from "./stats";

export type Highlight = components["schemas"]["Highlight"];
export type HighlightKind = components["schemas"]["HighlightKind"];
export type HighlightPage = components["schemas"]["HighlightPage"];
export type HighlightSettings = components["schemas"]["HighlightSettings"];
export type HighlightsWidget = components["schemas"]["HighlightsWidget"];
export type HighlightWidgetMode = HighlightsWidget["mode"];
export type HighlightImportResult = components["schemas"]["HighlightImportResult"];

export type HighlightFilter = {
  bookId?: number;
  q?: string;
  kinds?: HighlightKind[];
  starred?: boolean;
  trash?: boolean;
  sort?: "newest" | "oldest" | "book";
};

const PAGE = 60;

/** A filtered list, loaded a page at a time. */
export function useHighlights(f: HighlightFilter) {
  return useInfiniteQuery({
    queryKey: [...keys.highlights, "list", f],
    initialPageParam: 0,
    queryFn: async ({ pageParam }) =>
      unwrap(await api.GET("/highlights", { params: { query: { ...f, limit: PAGE, offset: pageParam } } })),
    getNextPageParam: (last, all) => {
      const n = all.reduce((s, p) => s + p.items.length, 0);
      return n < last.total && last.items.length > 0 ? n : undefined;
    },
    staleTime: 60_000,
    placeholderData: (prev) => prev,
  });
}

/**
 * One book's highlights and notes (bookmarks are not shown on the book page),
 * in reading order, a page at a time. `total` on each page is the full count,
 * so the page can name it before every page is loaded. No placeholder: the
 * previous book's quotes must never stand in for this one's.
 */
export function useBookHighlights(bookId: number) {
  return useInfiniteQuery({
    queryKey: [...keys.highlights, "book", bookId],
    initialPageParam: 0,
    queryFn: async ({ pageParam }) =>
      unwrap(
        await api.GET("/highlights", {
          params: { query: { bookId, kinds: ["highlight", "note"], sort: "book", limit: BOOK_PAGE, offset: pageParam } },
        }),
      ),
    getNextPageParam: (last, all) => {
      const n = all.reduce((s, p) => s + p.items.length, 0);
      return n < last.total && last.items.length > 0 ? n : undefined;
    },
    staleTime: 60_000,
  });
}

/** Book page: most books fit in one page; more load when the owner asks for all. */
export const BOOK_PAGE = 200;

export function useHighlightSummary() {
  return useQuery({
    queryKey: [...keys.highlights, "summary"],
    queryFn: async () => unwrap(await api.GET("/highlights/summary")),
    staleTime: 60_000,
  });
}

/**
 * Patches a highlight in every cached highlight list and book list
 * (optimistic edits); `fn` returns null to take it out. Other highlight
 * queries (the home widget, the summary, settings) have shapes of their own
 * and are left to the refetch that follows every edit (BS-52). A page that
 * does not hold the highlight is kept as it is.
 */
function patchCached(qc: ReturnType<typeof useQueryClient>, id: number, fn: (h: Highlight) => Highlight | null) {
  for (const part of ["list", "book"] as const) {
    qc.setQueriesData<InfiniteData<HighlightPage>>({ queryKey: [...keys.highlights, part] }, (old) => {
      if (!old?.pages) return old;
      const at = old.pages.findIndex((p) => p.items.some((h) => h.id === id));
      if (at < 0) return old;
      const page = old.pages[at];
      const i = page.items.findIndex((h) => h.id === id);
      const next = fn(page.items[i]);
      if (next) return { ...old, pages: old.pages.with(at, { ...page, items: page.items.with(i, next) }) };
      // Taken out: every page names the list's total, so all of them count one fewer.
      const pages = old.pages.map((p, n) => ({ ...p, items: n === at ? p.items.toSpliced(i, 1) : p.items, total: p.total - 1 }));
      return { ...old, pages };
    });
  }
}

export function useStarHighlight() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: (v: { starred: boolean }) => (v.starred ? "The highlight was not starred" : "The star was not taken off") },
    mutationFn: async ({ id, starred }: { id: number; starred: boolean }) =>
      unwrap(await api.PATCH("/highlights/{highlightId}", { params: { path: { highlightId: id } }, body: { starred } })),
    onMutate: ({ id, starred }) => patchCached(qc, id, (h) => ({ ...h, starred })),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.highlights }),
  });
}

/** Sends one highlight to Hardcover as a quote (`send`), or takes it off again. The server never adds it twice. */
export function useHighlightOnHardcover() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "Hardcover did not get the change to the highlight", inline: useShownHere() },
    mutationFn: async ({ id, send }: { id: number; send: boolean }) => {
      const params = { params: { path: { highlightId: id } } };
      return unwrap(
        send
          ? await api.POST("/highlights/{highlightId}/hardcover", params)
          : await api.DELETE("/highlights/{highlightId}/hardcover", params),
      );
    },
    onSuccess: (now, { id }) =>
      patchCached(qc, id, (h) => ({ ...h, onHardcover: now.onHardcover, hardcoverSentAt: now.hardcoverSentAt })),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.highlights }),
  });
}

export function useDeleteHighlight() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The highlight was not deleted" },
    mutationFn: async (id: number) => {
      const res = await api.DELETE("/highlights/{highlightId}", { params: { path: { highlightId: id } } });
      if (!res.response.ok) unwrap(res);
    },
    onMutate: (id) => patchCached(qc, id, () => null),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.highlights }),
  });
}

export function useRestoreHighlight() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The highlight was not restored" },
    mutationFn: async (id: number) =>
      unwrap(await api.POST("/highlights/{highlightId}/restore", { params: { path: { highlightId: id } } })),
    onMutate: (id) => patchCached(qc, id, () => null),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.highlights }),
  });
}

export function useHighlightSettings() {
  return useQuery({
    queryKey: [...keys.highlights, "settings"],
    queryFn: async () => unwrap(await api.GET("/highlights/settings")),
    staleTime: Infinity,
  });
}

let lastHighlightSave = 0;

/** Saves reach the server one at a time, in order, so the last pick is the one kept (BS-49). */
export function useSetHighlightSettings() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The highlight settings were not saved" },
    scope: { id: "highlight-settings" },
    mutationFn: async (s: HighlightSettings) => unwrap(await api.PUT("/highlights/settings", { body: s })),
    onMutate: (s) => {
      qc.setQueryData([...keys.highlights, "settings"], s);
      return { save: ++lastHighlightSave };
    },
    onSettled: (_d, _e, _v, ctx) => {
      if (ctx?.save === lastHighlightSave) return qc.invalidateQueries({ queryKey: [...keys.highlights, "settings"] });
    },
  });
}

export function useImportKoboDB() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The highlights were not imported", inline: useShownHere() },
    mutationFn: async (file: File) => {
      const fd = new FormData();
      fd.append("file", file);
      const res = await fetch(`${import.meta.env.VITE_API_ORIGIN ?? ""}/api/highlights/import`, { method: "POST", body: fd });
      const data = await res.json();
      if (!res.ok) throw new ApiError(data?.error ?? `HTTP ${res.status}`, res.status);
      return data as HighlightImportResult;
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: keys.highlights });
      qc.invalidateQueries({ queryKey: statsKey }); // the reading times
    },
  });
}

/** "p. 123", "p. ~123", or the percent. */
export function placeLabel(h: Highlight): string {
  if (h.pageLabel) return h.pageSource === "estimate" ? `p. ~${h.pageLabel}` : `p. ${h.pageLabel}`;
  return h.position != null ? `${Math.round(h.position * 100)} %` : "";
}

/**
 * The place and the chapter: "p. ~123 · Chapter One". The place comes first,
 * so where the line is cut off it is the chapter that gets shorter.
 */
export function whereLabel(h: Highlight): string {
  return [placeLabel(h), h.chapterTitle].filter(Boolean).join(" · ");
}

export function coverUrl(h: Highlight): string | undefined {
  return h.coverVersion ? `/api/books/${h.bookId}/cover?v=${h.coverVersion}` : undefined;
}

// ---- home Highlights widget (feat/highlights-widget) ----

/** What the Highlights widget shows in one mode; the server picks (quote of the day, newest, ...). */
export function useHighlightsWidget(mode: HighlightWidgetMode, limit: number) {
  return useQuery({
    queryKey: [...keys.highlights, "widget", mode, mode === "latest" || mode === "reading" ? limit : 0],
    queryFn: async () => unwrap(await api.GET("/highlights/widget", { params: { query: { mode, limit } } })),
    placeholderData: keepPreviousData,
    staleTime: 5 * 60_000,
  });
}

/** "Show another" for the quote of the day: a random highlight, not the one shown. Kept until reload. */
export function useShuffleHighlight() {
  return useMutation({
    meta: { failed: "Could not get another highlight" },
    mutationFn: async (exclude: number | undefined) =>
      unwrap(await api.GET("/highlights/widget", { params: { query: { mode: "quote", shuffle: true, exclude } } })).items[0] ?? null,
  });
}
