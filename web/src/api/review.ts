// The review queue: everything waiting for a decision (suspected duplicates,
// uncertain Hardcover matches, ...). Kept live by `review` events; Hardcover
// matches and metadata settings by `hardcover` events.
import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, unwrap, type Book } from "./client";
import { keys } from "./keys";
import { upsertJob } from "./events";
import type { components } from "./schema";

export type ReviewItem = components["schemas"]["ReviewItem"];
export type OwnReview = components["schemas"]["OwnReview"];
export type ReviewPage = components["schemas"]["ReviewPage"];
export type HardcoverBook = components["schemas"]["HardcoverBook"];
export type HardcoverMatch = components["schemas"]["HardcoverMatch"];
export type HardcoverCandidate = components["schemas"]["HardcoverCandidate"];
export type MetadataSettings = components["schemas"]["HardcoverMetadataSettings"];
export type MetadataFieldMode = components["schemas"]["MetadataFieldMode"];
export type MetadataSource = components["schemas"]["MetadataSource"];

/** Review kinds the UI knows how to show. */
export const KIND_DUPLICATE = "duplicate";
export const KIND_MATCH = "hardcover.match";
/** A book finished on the Kobo that wants stars and a review. */
export const KIND_RATE = "reading.rate";

export type ReviewCounts = components["schemas"]["ReviewCounts"];

/**
 * The oldest waiting items of these kinds (comma separated; all kinds if
 * left out), with the counts of the whole queue. The server filters, so an
 * item behind many of another kind is found (BS-37).
 */
export function useReviewQueue(kinds?: string, limit = 500) {
  return useQuery({
    queryKey: keys.reviewQueue(kinds || "all", limit),
    queryFn: async () =>
      unwrap(await api.GET("/review", { params: { query: { limit, ...(kinds ? { kind: kinds } : {}) } } })),
    staleTime: Infinity,
    placeholderData: keepPreviousData,
  });
}

/** The queue's counts only, for badges: no items are loaded (PERF-06). */
export function useReviewCounts() {
  return useQuery({
    queryKey: keys.reviewCounts,
    queryFn: async () => unwrap(await api.GET("/review/counts")),
    staleTime: Infinity,
  });
}

/** How many items wait (for badges). */
export function useReviewCount() {
  return useReviewCounts().data?.total;
}

/** Takes items out of every cached queue page and the counts at once. */
function dropItems(qc: QueryClient, gone: (i: ReviewItem) => boolean) {
  const removed = new Map<number, string>();
  for (const [, page] of qc.getQueriesData<ReviewPage>({ queryKey: keys.reviewQueues }))
    page?.items.forEach((i) => gone(i) && removed.set(i.id, i.kind));
  if (!removed.size) return;
  const byKind = (old: Record<string, number>) => {
    const out = { ...old };
    for (const k of removed.values()) out[k] = Math.max(0, (out[k] ?? 1) - 1);
    return out;
  };
  const total = (n: number) => Math.max(0, n - removed.size);
  qc.setQueriesData<ReviewPage>({ queryKey: keys.reviewQueues }, (old) =>
    old && { items: old.items.filter((i) => !removed.has(i.id)), total: total(old.total), byKind: byKind(old.byKind) },
  );
  qc.setQueryData<ReviewCounts>(keys.reviewCounts, (old) => old && { total: total(old.total), byKind: byKind(old.byKind) });
}

/** The decision was made on values that have changed since; nothing was done. */
export class StaleDecisionError extends Error {}

type Decision = { id: number; action: string; choice?: number | null; seen?: components["schemas"]["ReviewSeenValue"][] };

export function useResolveReview() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, action, choice, seen }: Decision) => {
      const res = await api.POST("/review/{itemId}/resolve", { params: { path: { itemId: id } }, body: { action, choice, seen } });
      if (res.response.status === 409) throw new StaleDecisionError("The values changed since they were shown.");
      return unwrap(res);
    },
    // Optimistic: drop the item right away; the event stream confirms.
    onMutate: ({ id }) => dropItems(qc, (i) => i.id === id),
    onError: (e) => {
      if (e instanceof StaleDecisionError) qc.invalidateQueries({ queryKey: keys.hcConflicts });
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.review }),
  });
}

/** Whether the last decision was refused as out of date, for this item. */
export const wasStale = (m: ReturnType<typeof useResolveReview>, itemId: number | undefined) =>
  m.error instanceof StaleDecisionError && m.variables?.id === itemId;

// ---- stars and review of a finished book ----

/** What the rating form starts from; always fetched anew, never from the cache. */
export function useOwnReview(bookId: number) {
  return useQuery({
    queryKey: keys.ownReview(bookId),
    queryFn: async () => unwrap(await api.GET("/books/{bookId}/review", { params: { path: { bookId } } })),
    gcTime: 0,
  });
}

/** Saves stars and review; the server sends them to Hardcover. */
export function useSaveOwnReview(bookId: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: components["schemas"]["OwnReviewInput"]) =>
      unwrap(await api.PUT("/books/{bookId}/review", { params: { path: { bookId } }, body })),
    // The book leaves the queue once it is saved, not before: if saving
    // fails, the form with the text stays on screen.
    onSuccess: () => {
      dropItems(qc, (i) => i.kind === KIND_RATE && i.book.id === bookId);
      qc.invalidateQueries({ queryKey: keys.review });
      qc.invalidateQueries({ queryKey: keys.books });
    },
  });
}

// ---- Hardcover matches (for the review screen) ----

const matchQuery = (bookId: number) => ({
  queryKey: keys.hcMatch(bookId),
  queryFn: async () => unwrap(await api.GET("/hardcover/matches/{bookId}", { params: { path: { bookId } } })),
  staleTime: 60_000,
});

/** Matching state and candidates of one library book. */
export function useHardcoverMatch(bookId: number | undefined) {
  return useQuery({ ...matchQuery(bookId ?? 0), enabled: !!bookId });
}

export function prefetchHardcoverMatch(qc: QueryClient, bookId: number) {
  return qc.prefetchQuery(matchQuery(bookId));
}

/** Live Hardcover search (cached a day on the server). */
export function useHardcoverSearch(q: string) {
  const query = q.trim();
  return useQuery({
    queryKey: keys.hcSearch(query),
    queryFn: async () => unwrap(await api.GET("/hardcover/search", { params: { query: { q: query } } })).items,
    enabled: query.length >= 2,
    staleTime: 5 * 60_000,
    placeholderData: keepPreviousData,
  });
}

// ---- Hardcover metadata on books ----

export function useMetadataSettings() {
  return useQuery({
    queryKey: keys.hcMetadata,
    queryFn: async () => unwrap(await api.GET("/hardcover/metadata")),
    staleTime: Infinity,
  });
}

export function useSetMetadataSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: MetadataSettings) => unwrap(await api.PUT("/hardcover/metadata", { body })),
    onMutate: (body) => qc.setQueryData(keys.hcMetadata, body),
    onSuccess: (data) => qc.setQueryData(keys.hcMetadata, data),
    onError: () => qc.invalidateQueries({ queryKey: keys.hcMetadata }),
  });
}

/** Show a book with Hardcover's details or the file's own (runs as a job). */
export function useSetMetadataSource(bookId: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (source: MetadataSource) =>
      unwrap(await api.PUT("/books/{bookId}/metadata", { params: { path: { bookId } }, body: { source } })),
    onMutate: (source) => {
      qc.setQueryData<Book>(keys.book(bookId), (old) => (old ? { ...old, metadataSource: source } : old));
    },
    onSuccess: (job) => upsertJob(qc, job),
  });
}
