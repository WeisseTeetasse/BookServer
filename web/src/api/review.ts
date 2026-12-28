// The review queue: everything waiting for a decision (suspected duplicates,
// uncertain Hardcover matches, ...). Kept live by `review` events; Hardcover
// matches and metadata settings by `hardcover` events.
import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient, type QueryKey } from "@tanstack/react-query";
import { api, unwrap, type Book } from "./client";
import { keys } from "./keys";
import { isLastSave, useNewestSave } from "./saves";
import { upsertJob } from "./events";
import type { components } from "./schema";
import { useShownHere } from "./queryClient";

export type ReviewItem = components["schemas"]["ReviewItem"];
export type OwnReview = components["schemas"]["OwnReview"];
export type ReviewPage = components["schemas"]["ReviewPage"];
export type HardcoverBook = components["schemas"]["HardcoverBook"];
export type HardcoverMatch = components["schemas"]["HardcoverMatch"];
export type HardcoverCandidate = components["schemas"]["HardcoverCandidate"];
export type HardcoverLinkedShelf = components["schemas"]["HardcoverLinkedShelf"];
export type MetadataSettings = components["schemas"]["HardcoverMetadataSettings"];
export type MetadataFieldMode = components["schemas"]["MetadataFieldMode"];
export type MetadataSource = components["schemas"]["MetadataSource"];

/** Review kinds the UI knows how to show. */
export const KIND_DUPLICATE = "duplicate";
export const KIND_MATCH = "hardcover.match";
/** A book whose Hardcover record was merged into another one or deleted. */
export const KIND_GONE = "hardcover.gone";
/** A book finished on the Kobo that wants stars and a review. */
export const KIND_RATE = "reading.rate";
/** A read or given-up book that was open on the Kobo for longer: a reread? */
export const KIND_REREAD = "reading.reread";

export type ReviewCounts = components["schemas"]["ReviewCounts"];

/**
 * The oldest waiting items of these kinds (comma separated; all kinds if
 * left out), with the counts of the whole queue. The server filters, so an
 * item behind many of another kind is found (BS-37).
 */
export function useReviewQueue(kinds?: string, limit = 500) {
  const qc = useQueryClient();
  return useQuery({
    queryKey: keys.reviewQueue(kinds || "all", limit),
    queryFn: async () =>
      withoutDeciding(qc, unwrap(await api.GET("/review", { params: { query: { limit, ...(kinds ? { kind: kinds } : {}) } } }))),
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

/** Items whose decision is on its way to the server. */
const deciding = new WeakMap<QueryClient, Set<number>>();
const decidingNow = (qc: QueryClient) => deciding.get(qc) ?? deciding.set(qc, new Set()).get(qc)!;

/** Without some items, the counts following. */
function without(page: ReviewPage, gone: (i: ReviewItem) => boolean): ReviewPage {
  const out = page.items.filter(gone);
  if (!out.length) return page;
  const byKind = { ...page.byKind };
  for (const i of out) byKind[i.kind] = Math.max(0, (byKind[i.kind] ?? 1) - 1);
  return { items: page.items.filter((i) => !gone(i)), total: Math.max(0, page.total - out.length), byKind };
}

/**
 * The queue refetches whenever one decision is answered; the server may not
 * have seen a second one yet. Its item must not come back for that moment.
 */
const withoutDeciding = (qc: QueryClient, page: ReviewPage) => without(page, (i) => decidingNow(qc).has(i.id));

/** Puts items back where dropItems took them from (the server may be unreachable, so a refetch alone is not enough). */
function putBack(qc: QueryClient, was: [QueryKey, ReviewPage | undefined][], id: number) {
  let kind: string | undefined;
  for (const [key, old] of was) {
    const item = old?.items.find((i) => i.id === id);
    if (!item) continue;
    qc.setQueryData<ReviewPage>(key, (now) => {
      if (!now || now.items.some((i) => i.id === id)) return now;
      kind = item.kind;
      // Oldest first, as the server lists them.
      const at = now.items.findIndex((i) => i.createdAt > item.createdAt || (i.createdAt === item.createdAt && i.id > id));
      return {
        items: now.items.toSpliced(at < 0 ? now.items.length : at, 0, item),
        total: now.total + 1,
        byKind: { ...now.byKind, [item.kind]: (now.byKind[item.kind] ?? 0) + 1 },
      };
    });
  }
  const k = kind;
  if (k)
    qc.setQueryData<ReviewCounts>(keys.reviewCounts, (c) => c && { total: c.total + 1, byKind: { ...c.byKind, [k]: (c.byKind[k] ?? 0) + 1 } });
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

type Decision = {
  id: number;
  /** The book's title, to name the decision if it fails. */
  title?: string;
  /** Runs once the server took the decision, also when it was tried again or the page was left. */
  done?: () => void;
  action: string;
  choice?: number | null;
  seen?: components["schemas"]["ReviewSeenValue"][];
};

export function useResolveReview() {
  const qc = useQueryClient();
  return useMutation({
    meta: {
      failed: (v: Decision) => (v.title ? `Your decision on “${v.title}” was not saved` : "Your decision was not saved"),
      inline: (e) => e instanceof StaleDecisionError, // the item says so
    },
    mutationFn: async ({ id, action, choice, seen }: Decision) => {
      const res = await api.POST("/review/{itemId}/resolve", { params: { path: { itemId: id } }, body: { action, choice, seen } });
      if (res.response.status === 409) throw new StaleDecisionError("The values changed since they were shown.");
      return unwrap(res);
    },
    // Optimistic: drop the item right away; the event stream confirms.
    onMutate: ({ id }) => {
      const was = qc.getQueriesData<ReviewPage>({ queryKey: keys.reviewQueues });
      decidingNow(qc).add(id);
      dropItems(qc, (i) => i.id === id);
      return { was };
    },
    onSuccess: (_d, { done }) => done?.(),
    onError: (e, { id }, ctx) => {
      if (e instanceof StaleDecisionError) qc.invalidateQueries({ queryKey: keys.hcConflicts });
      else if (ctx) putBack(qc, ctx.was, id);
    },
    onSettled: (_d, e, { id }) => {
      decidingNow(qc).delete(id);
      const refetched = qc.invalidateQueries({ queryKey: keys.review });
      // An ordinary failure is told at once, not after a refetch that may fail too.
      return e && !(e instanceof StaleDecisionError) ? undefined : refetched;
    },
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
    meta: { failed: "Your review was not saved", inline: useShownHere() },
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

/**
 * Change match (book page): link the book to another Hardcover book. The
 * server takes back what came from the old one; removeOld also takes the old
 * one off the Hardcover shelves.
 */
export function useChangeMatch(bookId: number) {
  const qc = useQueryClient();
  return useMutation({
    // The dialog shows what failed while it is open.
    meta: { failed: "The match was not changed", inline: useShownHere() },
    mutationFn: async (v: { hardcoverBookId: number; removeOld: boolean }) =>
      unwrap(await api.PUT("/hardcover/matches/{bookId}", { params: { path: { bookId } }, body: v })),
    onSuccess: (m) => {
      qc.setQueryData(keys.hcMatch(bookId), m);
      qc.invalidateQueries({ queryKey: keys.books });
      qc.invalidateQueries({ queryKey: keys.upNext(bookId) });
      qc.invalidateQueries({ queryKey: keys.review });
    },
  });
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

const metadataSaveKey = ["hardcover-metadata", "save"] as const;

export function useMetadataSettings() {
  const saved = useQuery({
    queryKey: keys.hcMetadata,
    queryFn: async () => unwrap(await api.GET("/hardcover/metadata")),
    staleTime: Infinity,
  });
  return { ...saved, data: useNewestSave(metadataSaveKey, saved.data) };
}

/** Saves reach the server one at a time, in order, so no change undoes the one before it. */
export function useSetMetadataSettings() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The details settings were not saved" },
    scope: { id: "hardcover-metadata" },
    mutationKey: metadataSaveKey,
    mutationFn: async (body: MetadataSettings) => unwrap(await api.PUT("/hardcover/metadata", { body })),
    onMutate: (body) => qc.setQueryData(keys.hcMetadata, body),
    onSettled: () => {
      if (isLastSave(qc, metadataSaveKey)) return qc.invalidateQueries({ queryKey: keys.hcMetadata });
    },
  });
}

/** Show a book with Hardcover's details or the file's own (runs as a job). */
export function useSetMetadataSource(bookId: number) {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The book still shows its old details" },
    mutationFn: async (source: MetadataSource) =>
      unwrap(await api.PUT("/books/{bookId}/metadata", { params: { path: { bookId } }, body: { source } })),
    onMutate: (source) => {
      qc.setQueryData<Book>(keys.book(bookId), (old) => (old ? { ...old, metadataSource: source } : old));
    },
    onSuccess: (job) => upsertJob(qc, job),
  });
}
