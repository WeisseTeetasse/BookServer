// Hardcover two-way sync: rules, state, preview, log. Kept live by
// `hardcover` events (events.ts invalidates keys.hardcover, and the preview
// once a sync run ends).
import { useEffect, useState } from "react";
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
  preview: (s: SyncSettings | undefined) => [...keys.hcSyncPreview, s] as const,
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

/**
 * Rule saves and "Sync now" share one queue: they reach the server one at a
 * time, in the order they were made, so a sync always runs under the rules
 * shown when it was started, and the last rules picked are the ones kept
 * (BS-48).
 */
const settingsScope = { id: "hardcover-sync-settings" };
let lastSave = 0;

/** Saves the rules; the page shows the new values right away. */
export function useSaveSyncSettings() {
  const qc = useQueryClient();
  return useMutation({
    scope: settingsScope,
    mutationFn: async (body: SyncSettings) => unwrap(await api.PUT("/hardcover/sync/settings", { body })),
    onMutate: (body) => {
      qc.setQueryData<SyncStatus>(k.status, (old) => (old ? { ...old, settings: body } : old));
      return { save: ++lastSave };
    },
    // Only after the last save: an earlier save's answer would show older
    // rules while newer ones still wait their turn.
    onSettled: (_d, _e, _v, ctx) => {
      if (ctx?.save === lastSave) return qc.invalidateQueries({ queryKey: k.status });
    },
  });
}

/** How long rule changes settle before the preview is asked again. */
export const PREVIEW_SETTLE_MS = 300;

/**
 * What a sync would do under these rules; changes nothing. Rules changed in
 * quick succession are asked about once they settle, and a question no
 * longer wanted (rules changed again, page left, a run ended) is cancelled,
 * so at most one preview is in flight.
 */
export function useSyncPreview(settings: SyncSettings | undefined) {
  const [settled, setSettled] = useState(settings);
  useEffect(() => {
    if (settled === undefined) {
      setSettled(settings); // the first rules need no waiting
      return;
    }
    const t = window.setTimeout(() => setSettled(settings), PREVIEW_SETTLE_MS);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only new rules restart the wait
  }, [settings]);
  return useQuery({
    queryKey: k.preview(settled),
    enabled: !!settled,
    queryFn: async ({ signal }) => unwrap(await api.POST("/hardcover/sync/preview", { body: settled, signal })),
    placeholderData: keepPreviousData,
    staleTime: Infinity, // kept fresh by events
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

/** Starts a sync once every rule change made before it is saved. */
export function useRunSync() {
  return useMutation({ scope: settingsScope, mutationFn: async () => unwrap(await api.POST("/hardcover/sync/run")) });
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
      qc.invalidateQueries({ queryKey: keys.hcSyncPreview });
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
      qc.invalidateQueries({ queryKey: keys.hcSyncPreview });
    },
  });
}
