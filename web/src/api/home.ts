// Data for the home widgets (feat/widget-home). Keys sit under ["books", …]
// so `library` events refresh them, and Hardcover ones under ["hardcover", …]
// so `hardcover` events do. Widgets never poll.
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import type { components } from "./schema";

export type CurrentRead = components["schemas"]["CurrentRead"];
export type OnThisDay = components["schemas"]["OnThisDay"];
export type FinishedBook = components["schemas"]["FinishedBook"];
export type HardcoverList = components["schemas"]["HardcoverList"];
export type HardcoverListDetail = components["schemas"]["HardcoverListDetail"];
export type HardcoverListEntry = components["schemas"]["HardcoverListEntry"];
export type HomeList = components["schemas"]["HomeList"];
export type HomeListBook = components["schemas"]["HomeListBook"];
export type HomeListSource = components["schemas"]["HomeListSource"];

export const homeKeys = {
  reading: ["books", "home", "reading"] as const,
  rediscover: (count: number, offset: number) => ["books", "home", "rediscover", count, offset] as const,
  onThisDay: (yearsAgo: number) => ["books", "home", "onThisDay", yearsAgo] as const,
  finished: (year?: number) => ["books", "home", "finished", year ?? 0] as const,
  hcLists: ["hardcover", "lists"] as const,
  hcList: (id: number) => ["hardcover", "lists", id] as const,
  // Under ["books", "home"]: refreshed by library events (ownership) and hardcover events (the lists).
  listSources: ["books", "home", "hclists"] as const,
  homeList: (source: string, limit: number) => ["books", "home", "hclist", source, limit] as const,
};

/** What a "Hardcover list" widget can show: Want to read and the person's lists, plus the automatic choice. */
export function useHomeListSources() {
  return useQuery({
    queryKey: homeKeys.listSources,
    queryFn: async () => unwrap(await api.GET("/home/hardcover-lists")),
    staleTime: 5 * 60_000,
  });
}

/** Books of one list or status ("" = automatic); null when the list is gone. */
export function useHomeList(source: string, limit: number) {
  return useQuery({
    queryKey: homeKeys.homeList(source, limit),
    queryFn: async () => {
      const res = await api.GET("/home/hardcover-list", { params: { query: { source: source || undefined, limit } } });
      if (res.response.status === 404) return null;
      return unwrap(res);
    },
    placeholderData: keepPreviousData,
    staleTime: 5 * 60_000,
  });
}

/** Books being read, most recently read first. */
export function useCurrentReads() {
  return useQuery({
    queryKey: homeKeys.reading,
    queryFn: async () => unwrap(await api.GET("/home/reading")).items,
    staleTime: 60_000,
  });
}

/** Unread books in the day's shuffled order. */
export function useRediscover(count: number, offset: number) {
  return useQuery({
    queryKey: homeKeys.rediscover(count, offset),
    queryFn: async () => unwrap(await api.GET("/home/rediscover", { params: { query: { count, offset } } })),
    placeholderData: keepPreviousData,
    staleTime: 5 * 60_000,
  });
}

export function useOnThisDay(yearsAgo = 1) {
  return useQuery({
    queryKey: homeKeys.onThisDay(yearsAgo),
    queryFn: async () => unwrap(await api.GET("/home/on-this-day", { params: { query: { yearsAgo } } })),
    staleTime: 5 * 60_000,
  });
}

export function useFinishedInYear(year?: number) {
  return useQuery({
    queryKey: homeKeys.finished(year),
    queryFn: async () => unwrap(await api.GET("/home/finished", { params: { query: year ? { year } : {} } })),
    staleTime: 5 * 60_000,
  });
}

/** The person's Hardcover lists (own first, then followed), from the server's cache. */
export function useHardcoverLists(enabled = true) {
  return useQuery({
    enabled,
    queryKey: homeKeys.hcLists,
    queryFn: async () => unwrap(await api.GET("/hardcover/lists")).items,
    staleTime: 5 * 60_000,
  });
}

/** One Hardcover list with its books in order; 0 = none chosen. */
export function useHardcoverList(id: number) {
  return useQuery({
    queryKey: homeKeys.hcList(id),
    queryFn: async () => {
      const res = await api.GET("/hardcover/lists/{listId}", { params: { path: { listId: id } } });
      if (res.response.status === 404) return null;
      return unwrap(res);
    },
    enabled: id > 0,
    staleTime: 5 * 60_000,
  });
}

export type ReadingStats = components["schemas"]["ReadingStats"];
export type ReadingStreak = components["schemas"]["ReadingStreak"];
export type ReadingDay = components["schemas"]["ReadingDay"];
export type HardcoverGoal = components["schemas"]["HardcoverGoal"];

// Stats and the streak change with the library (Kobo progress) and with the
// Hardcover journal; events.ts refreshes ["books", "home"] on both.
export function useReadingStats(days = 30) {
  return useQuery({
    queryKey: ["books", "home", "stats", days] as const,
    queryFn: async () => unwrap(await api.GET("/home/stats", { params: { query: { days } } })),
    staleTime: 5 * 60_000,
  });
}

export function useReadingStreak(weeks = 26) {
  return useQuery({
    queryKey: ["books", "home", "streak", weeks] as const,
    queryFn: async () => unwrap(await api.GET("/home/streak", { params: { query: { weeks } } })),
    staleTime: 5 * 60_000,
  });
}

/** Reading goals from Hardcover (read only), current ones first. */
export function useHardcoverGoals() {
  return useQuery({
    queryKey: ["hardcover", "goals"] as const,
    queryFn: async () => unwrap(await api.GET("/hardcover/goals")).items,
    staleTime: 5 * 60_000,
  });
}
