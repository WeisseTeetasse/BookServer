import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Job, type JobTask, type Pref, type ReadingStatus } from "./client";
import { keys } from "./keys";
import { patchJobTasks, upsertJob } from "./events";
import { type Inline } from "./queryClient";

export function useHealth() {
  return useQuery({ queryKey: keys.health, queryFn: async () => unwrap(await api.GET("/health")) });
}

/** One measurement of the server, taken anew on every visit (no events, no polling). */
export function useSystemInfo() {
  return useQuery({
    queryKey: keys.systemInfo,
    queryFn: async ({ signal }) => unwrap(await api.GET("/system/info", { signal })), // leaving stops the measuring
    gcTime: 0, // old numbers are not worth showing
    refetchOnWindowFocus: false,
  });
}

/** Processor use, which the server watches for half a second. Asked once the
 * rest is there, so it holds nothing up and the measuring of the rest does
 * not count. */
export function useSystemProcessor(enabled: boolean) {
  return useQuery({
    queryKey: keys.systemProcessor,
    queryFn: async ({ signal }) => unwrap(await api.GET("/system/processor", { signal })),
    enabled,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
}

/** Recent jobs, kept live by the event stream (no polling). */
export function useJobs() {
  return useQuery({
    queryKey: keys.jobs,
    queryFn: async () => unwrap(await api.GET("/jobs", { params: { query: { limit: 100 } } })),
    staleTime: Infinity,
  });
}

/** The runs going now, oldest first (one per busy worker). */
export function useRunningJobs() {
  return useQuery({
    queryKey: keys.runningJobs,
    queryFn: async () => unwrap(await api.GET("/jobs", { params: { query: { status: "running", limit: 50 } } })).items.toSorted((a, b) => a.id - b.id),
    staleTime: 30_000,
  });
}

/** Every task once with its last and next run (server groups the runs). */
export function useJobTasks() {
  return useQuery({
    queryKey: keys.jobTasks,
    queryFn: async () => unwrap(await api.GET("/jobs/tasks")).items,
    staleTime: 30_000,
    // The next run times move without an event; a slow refresh keeps them right.
    refetchInterval: 60_000,
  });
}

export function useCreateJob() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The job did not start" },
    mutationFn: async (body: { kind: string; title?: string; params?: Record<string, unknown> }) =>
      unwrap(await api.POST("/jobs", { body })),
    onSuccess: (job) => upsertJob(qc, job),
  });
}

export function useCancelJob() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The job was not cancelled" },
    mutationFn: async (id: number) => unwrap(await api.POST("/jobs/{jobId}/cancel", { params: { path: { jobId: id } } })),
    // Optimistic: show it as cancelled right away; the event stream confirms.
    onMutate: (id) => {
      const job = qc.getQueryData<{ items: Job[] }>(keys.jobs)?.items.find((j) => j.id === id);
      if (job && (job.status === "queued" || job.status === "running")) {
        upsertJob(qc, { ...job, status: "canceled", message: "Cancelling…" });
      }
      // The Jobs page: the run says so in place until it has stopped.
      qc.setQueryData<Job[]>(keys.runningJobs, (old) => old?.map((j) => (j.id === id ? { ...j, message: "Cancelling…" } : j)));
      qc.setQueryData<JobTask[]>(keys.jobTasks, (old) =>
        old?.map((t) => (t.active?.id === id ? { ...t, active: { ...t.active, message: "Cancelling…" } } : t)),
      );
    },
    onSuccess: (job) => {
      // A run still stopping is reported as running: keep "Cancelling…"
      // rather than flip back; its end arrives on the event stream.
      if (job.status !== "running") {
        upsertJob(qc, job);
        patchJobTasks(qc, job);
      }
    },
    onError: () => qc.invalidateQueries({ queryKey: keys.jobs }),
  });
}

export type BookListParams = {
  q?: string;
  sort?: "added" | "title" | "author" | "series" | "published" | "shelf";
  order?: "asc" | "desc";
  status?: ReadingStatus;
  shelfId?: number;
  limit?: number;
};

export function useBooks(params: BookListParams) {
  return useQuery({
    queryKey: keys.booksList(params),
    queryFn: async () => unwrap(await api.GET("/books", { params: { query: params } })),
    placeholderData: keepPreviousData,
  });
}

// ---- UI preferences (opaque JSON the UI stores for itself, e.g. layouts) ----

/**
 * A stored preference, or null when it was never saved. Kept fresh by `prefs` events.
 * `placeholder` (e.g. a copy from localStorage) is shown until the server answers.
 */
export function usePref<T>(key: string, placeholder?: T) {
  return useQuery({
    queryKey: keys.pref(key),
    queryFn: async (): Promise<T | null> => {
      const res = await api.GET("/prefs/{key}", { params: { path: { key } } });
      if (res.response.status === 404) return null;
      return unwrap(res).value as T;
    },
    staleTime: Infinity,
    // `never`: TanStack cannot prove a generic T is not a function; a JSON value never is.
    placeholderData: placeholder as never,
  });
}

/** Saves a preference. The cache is updated at once (optimistic); the server confirms. */
export function useSavePref<T>(key: string, inline?: Inline) {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "Your choice was not saved", inline },
    mutationKey: ["savePref", key],
    scope: { id: `pref-${key}` }, // one at a time, so the last value is the one kept
    mutationFn: async (value: T): Promise<Pref> =>
      unwrap(await api.PUT("/prefs/{key}", { params: { path: { key } }, body: { value } })),
    onMutate: async (value) => {
      await qc.cancelQueries({ queryKey: keys.pref(key) });
      qc.setQueryData(keys.pref(key), value);
    },
  });
}
