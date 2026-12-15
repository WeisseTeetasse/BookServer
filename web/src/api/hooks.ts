import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Job } from "./client";
import { keys } from "./keys";
import { upsertJob } from "./events";

export function useHealth() {
  return useQuery({ queryKey: keys.health, queryFn: async () => unwrap(await api.GET("/health")) });
}

/** Recent jobs, kept live by the event stream (no polling). */
export function useJobs() {
  return useQuery({
    queryKey: keys.jobs,
    queryFn: async () => unwrap(await api.GET("/jobs", { params: { query: { limit: 100 } } })),
    staleTime: Infinity,
  });
}

export function useCreateJob() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: { kind: string; title?: string; params?: Record<string, unknown> }) =>
      unwrap(await api.POST("/jobs", { body })),
    onSuccess: (job) => upsertJob(qc, job),
  });
}

export function useCancelJob() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: number) => unwrap(await api.POST("/jobs/{jobId}/cancel", { params: { path: { jobId: id } } })),
    // Optimistic: show it as cancelled right away; the event stream confirms.
    onMutate: (id) => {
      const job = qc.getQueryData<{ items: Job[] }>(keys.jobs)?.items.find((j) => j.id === id);
      if (job && (job.status === "queued" || job.status === "running")) {
        upsertJob(qc, { ...job, status: "canceled", message: "Cancelling…" });
      }
    },
    onSuccess: (job) => upsertJob(qc, job),
    onError: () => qc.invalidateQueries({ queryKey: keys.jobs }),
  });
}

export type BookListParams = {
  q?: string;
  sort?: "added" | "title" | "author" | "series" | "published";
  order?: "asc" | "desc";
  limit?: number;
};

export function useBooks(params: BookListParams) {
  return useQuery({
    queryKey: keys.booksList(params),
    queryFn: async () => unwrap(await api.GET("/books", { params: { query: params } })),
    placeholderData: keepPreviousData,
  });
}
