// The review queue: everything waiting for a decision (suspected duplicates,
// uncertain Hardcover matches, ...). Kept live by `review` events.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import { keys } from "./keys";
import type { components } from "./schema";

export type ReviewItem = components["schemas"]["ReviewItem"];
export type ReviewPage = components["schemas"]["ReviewPage"];

export function useReviewQueue(kind?: string) {
  return useQuery({
    queryKey: [...keys.review, kind ?? "all"],
    queryFn: async () => unwrap(await api.GET("/review", { params: { query: kind ? { kind } : {} } })),
    staleTime: Infinity,
  });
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
