// Kobo devices, settings and KEPUB state (GET /api/kobo). Kept live by the
// `kobo` event (a device synced, was added, ...) and `library` events
// (KEPUB conversions).
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import { keys } from "./keys";
import { isLastSave, useNewestSave } from "./saves";
import type { components } from "./schema";

export type KoboStatus = components["schemas"]["KoboStatus"];
export type KoboDevice = components["schemas"]["KoboDevice"];
export type KoboSettings = components["schemas"]["KoboSettings"];
export type KoboWebHighlights = components["schemas"]["KoboWebHighlights"];

const saveKey = ["kobo-settings", "save"] as const;

export function useKobo() {
  const status = useQuery({
    queryKey: keys.kobo,
    queryFn: async () => unwrap(await api.GET("/kobo")),
    staleTime: Infinity,
  });
  const settings = useNewestSave(saveKey, status.data?.settings);
  return { ...status, data: status.data && settings && { ...status.data, settings } };
}

function patchDevices(qc: ReturnType<typeof useQueryClient>, fn: (d: KoboDevice[]) => KoboDevice[]) {
  qc.setQueryData<KoboStatus>(keys.kobo, (old) => (old ? { ...old, devices: fn(old.devices) } : old));
}

export function useAddKobo() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The Kobo was not added" },
    mutationFn: async (name: string) => unwrap(await api.POST("/kobo/devices", { body: { name } })),
    onSuccess: (d) => patchDevices(qc, (list) => [...list.filter((x) => x.id !== d.id), d]),
  });
}

export function useUpdateKobo() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The Kobo was not renamed" },
    mutationFn: async ({ id, name }: { id: number; name: string }) =>
      unwrap(await api.PATCH("/kobo/devices/{deviceId}", { params: { path: { deviceId: id } }, body: { name } })),
    onMutate: ({ id, name }) => patchDevices(qc, (list) => list.map((d) => (d.id === id ? { ...d, name } : d))),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.kobo }),
  });
}

export function useResetKobo() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The Kobo will not get every book again" },
    mutationFn: async (id: number) =>
      unwrap(await api.POST("/kobo/devices/{deviceId}/reset", { params: { path: { deviceId: id } } })),
    onSuccess: (d) => patchDevices(qc, (list) => list.map((x) => (x.id === d.id ? d : x))),
  });
}

export function useRemoveKobo() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The Kobo was not removed" },
    mutationFn: async (id: number) => {
      const res = await api.DELETE("/kobo/devices/{deviceId}", { params: { path: { deviceId: id } } });
      if (!res.response.ok) unwrap(res);
    },
    onMutate: (id) => patchDevices(qc, (list) => list.filter((d) => d.id !== id)),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.kobo }),
  });
}

/** Saves reach the server one at a time, in order, so no change undoes the one before it. */
export function useKoboSettings() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The Kobo settings were not saved" },
    scope: { id: "kobo-settings" },
    mutationKey: saveKey,
    mutationFn: async (s: KoboSettings) => unwrap(await api.PUT("/kobo/settings", { body: s })),
    onMutate: (s) => qc.setQueryData<KoboStatus>(keys.kobo, (old) => (old ? { ...old, settings: s } : old)),
    onSettled: () => {
      if (isLastSave(qc, saveKey)) return qc.invalidateQueries({ queryKey: keys.kobo });
    },
  });
}

export function useConvertKepubs() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The conversion did not start" },
    mutationFn: async (force: boolean) => {
      const res = await api.POST("/kobo/kepub/convert", { body: { force } });
      if (!res.response.ok) unwrap(res);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.kobo }),
  });
}

/** Books recently sent to a Kobo and the latest Kobo log lines (GET /kobo/activity). */
export function useKoboActivity() {
  return useQuery({
    queryKey: keys.koboActivity,
    queryFn: async () => unwrap(await api.GET("/kobo/activity", { params: { query: { books: 12, log: 15 } } })),
  });
}
