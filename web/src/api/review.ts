// The review queue: everything waiting for a decision (suspected duplicates,
// uncertain Hardcover matches, ...). Kept live by `review` events; Hardcover
// matches and metadata settings by `hardcover` events.
import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, unwrap, type Book } from "./client";
import { keys } from "./keys";
import { upsertJob } from "./events";
import type { components } from "./schema";

export type ReviewItem = components["schemas"]["ReviewItem"];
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

export function useReviewQueue(kind?: string) {
  return useQuery({
    queryKey: [...keys.review, kind ?? "all"],
    queryFn: async () =>
      unwrap(await api.GET("/review", { params: { query: { limit: 500, ...(kind ? { kind } : {}) } } })),
    staleTime: Infinity,
    placeholderData: keepPreviousData,
  });
}

/** How many items wait (for badges); shares the cache with the full queue. */
export function useReviewCount() {
  const { data } = useReviewQueue();
  return data?.total;
}

export function useResolveReview() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, action, choice }: { id: number; action: string; choice?: number | null }) =>
      unwrap(await api.POST("/review/{itemId}/resolve", { params: { path: { itemId: id } }, body: { action, choice } })),
    // Optimistic: drop the item right away; the event stream confirms.
    onMutate: ({ id }) => {
      qc.setQueriesData<ReviewPage>({ queryKey: keys.review }, (old) => {
        if (!old || !old.items.some((i) => i.id === id)) return old;
        const item = old.items.find((i) => i.id === id)!;
        const byKind = { ...old.byKind, [item.kind]: Math.max(0, (old.byKind[item.kind] ?? 1) - 1) };
        return { items: old.items.filter((i) => i.id !== id), total: Math.max(0, old.total - 1), byKind };
      });
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.review }),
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
