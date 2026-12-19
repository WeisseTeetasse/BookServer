// Hardcover two-way sync: rules, state, preview, log. Kept live by
// `hardcover` events (events.ts invalidates keys.hardcover).
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import { keys } from "./keys";
import { upsertJob } from "./events";
import type { components } from "./schema";

export type SyncSettings = components["schemas"]["HardcoverSyncSettings"];
export type SyncStatus = components["schemas"]["HardcoverSyncStatus"];
export type SyncChange = components["schemas"]["HardcoverSyncChange"];
export type SyncLogEntry = components["schemas"]["HardcoverSyncLogEntry"];
export type SyncConflict = components["schemas"]["HardcoverSyncConflict"];
export type SeenValue = components["schemas"]["ReviewSeenValue"];
export type SyncDirection = components["schemas"]["HardcoverSyncDirection"];
export type HardcoverDuplicate = components["schemas"]["HardcoverDuplicate"];

const k = {
  status: [...keys.hardcover, "sync"] as const,
  preview: (s: SyncSettings | undefined) => [...keys.hardcover, "sync-preview", s] as const,
  log: [...keys.hardcover, "sync-log"] as const,
  conflicts: keys.hcConflicts,
  oneSided: [...keys.hardcover, "sync-one-sided"] as const,
  connection: [...keys.hardcover, "status"] as const,
  duplicates: [...keys.hardcover, "duplicates"] as const,
};

export function useHardcoverConnection() {
  return useQuery({ queryKey: k.connection, queryFn: async () => unwrap(await api.GET("/hardcover")), staleTime: Infinity });
}

export function useSyncStatus() {
  return useQuery({ queryKey: k.status, queryFn: async () => unwrap(await api.GET("/hardcover/sync")), staleTime: Infinity });
}

/** Saves the rules; the page shows the new values right away. */
export function useSaveSyncSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (body: SyncSettings) => unwrap(await api.PUT("/hardcover/sync/settings", { body })),
    onMutate: (body) => {
      qc.setQueryData<SyncStatus>(k.status, (old) => (old ? { ...old, settings: body } : old));
    },
    onSettled: () => qc.invalidateQueries({ queryKey: k.status }),
  });
}

/** What a sync would do under these rules; changes nothing. */
export function useSyncPreview(settings: SyncSettings | undefined) {
  return useQuery({
    queryKey: k.preview(settings),
    enabled: !!settings,
    queryFn: async () => unwrap(await api.POST("/hardcover/sync/preview", { body: settings })),
    placeholderData: keepPreviousData,
  });
}

export function useSyncLog() {
  return useQuery({
    queryKey: k.log,
    queryFn: async () => unwrap(await api.GET("/hardcover/sync/log", { params: { query: { limit: 200 } } })),
    staleTime: Infinity,
  });
}

export function useSyncConflicts() {
  return useQuery({
    queryKey: k.conflicts,
    queryFn: async () => unwrap(await api.GET("/hardcover/sync/conflicts")),
    staleTime: Infinity,
  });
}

/** The values a decision is made on; the server refuses it if they are old. */
export const seenValues = (cs: SyncConflict[]): SeenValue[] =>
  cs.map(({ field, libraryValue, hardcoverValue }) => ({ field, libraryValue, hardcoverValue }));

export function useOneSided() {
  return useQuery({
    queryKey: k.oneSided,
    queryFn: async () => unwrap(await api.GET("/hardcover/sync/one-sided")),
    staleTime: Infinity,
  });
}

export function useRunSync() {
  return useMutation({ mutationFn: async () => unwrap(await api.POST("/hardcover/sync/run")) });
}

export function useRefreshHardcover() {
  return useMutation({ mutationFn: async () => unwrap(await api.POST("/hardcover/refresh")) });
}

/** Library books linked to a Hardcover record that is not on the shelves
 *  while another record of the same book is (Settings > Activity). */
export function useHardcoverDuplicates() {
  return useQuery({
    queryKey: k.duplicates,
    queryFn: async () => unwrap(await api.GET("/hardcover/duplicates")).items,
    staleTime: Infinity,
  });
}

/** "Check again": fetches the shelves and matches the book again (a job). */
export function useCheckDuplicate() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (bookId: number) =>
      unwrap(await api.POST("/hardcover/duplicates/{bookId}/check", { params: { path: { bookId } } })),
    onSuccess: (job) => upsertJob(qc, job),
  });
}

export const duplicatesKey = k.duplicates;

/** Stores the Hardcover token; the server checks it in a job and the
 *  status (account name or tokenRejected) follows via `hardcover` events. */
export function useSetHardcoverToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (token: string) => unwrap(await api.PUT("/hardcover/token", { body: { token } })),
    onSuccess: (j) => {
      upsertJob(qc, j);
      qc.invalidateQueries({ queryKey: keys.hardcover });
    },
  });
}

export function useRemoveHardcoverToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async () => unwrap(await api.DELETE("/hardcover/token")),
    onSuccess: (st) => {
      qc.setQueryData(k.connection, st);
      qc.invalidateQueries({ queryKey: keys.hardcover });
    },
  });
}
