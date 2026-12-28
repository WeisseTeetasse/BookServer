// The server log (GET /api/logs) and its level setting. The list refetches
// when `log` events arrive (events.ts), so the page follows along live.
import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import { keys } from "./keys";
import { isLastSave } from "./saves";
import type { components } from "./schema";

export type LogEntry = components["schemas"]["LogEntry"];
export type LogLevel = components["schemas"]["LogLevel"];
export type LogArea = components["schemas"]["LogArea"];
export type LogSettings = components["schemas"]["LogSettings"];

export interface LogFilter {
  level: LogLevel;
  areas: string[];
  q: string;
  bookId?: number;
  jobId?: number;
}

const PAGE = 300;

export function useLogs(f: LogFilter) {
  return useInfiniteQuery({
    queryKey: [...keys.logs, "list", f] as const,
    initialPageParam: 0,
    queryFn: async ({ pageParam }) =>
      unwrap(
        await api.GET("/logs", {
          params: {
            query: {
              level: f.level,
              area: f.areas.length ? f.areas.join(",") : undefined,
              q: f.q || undefined,
              bookId: f.bookId,
              jobId: f.jobId,
              before: pageParam || undefined,
              limit: PAGE,
            },
          },
        }),
      ),
    getNextPageParam: (last) => (last.items.length < PAGE ? undefined : last.items[last.items.length - 1].id),
    placeholderData: keepPreviousData,
    staleTime: Infinity,
  });
}

const settingsKey = [...keys.logs, "settings"] as const;
const levelSaveKey = ["log-level", "save"] as const;

export function useLogSettings() {
  return useQuery({
    queryKey: settingsKey,
    queryFn: async () => unwrap(await api.GET("/logs/settings")),
    staleTime: Infinity,
  });
}

/** Changes what the server records; the switch shows the new level at once. */
export function useSetLogLevel() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The log level was not saved" },
    scope: { id: "log-level" }, // one at a time, so the last pick is the one kept
    mutationKey: levelSaveKey,
    mutationFn: async (level: LogLevel) => unwrap(await api.PUT("/logs/settings", { body: { level } })),
    onMutate: (level) => qc.setQueryData<LogSettings>(settingsKey, (old) => (old ? { ...old, level } : old)),
    onSettled: () => {
      if (isLastSave(qc, levelSaveKey)) return qc.invalidateQueries({ queryKey: settingsKey });
    },
  });
}
