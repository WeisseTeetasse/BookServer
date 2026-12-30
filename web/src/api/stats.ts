// Data for the Stats pages. Keys sit under ["books", "home", …], so library
// and Hardcover events refresh them; nothing here polls.
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import type { components } from "./schema";

type S = components["schemas"];
export type StatsBook = S["StatsBook"];
export type StatsMonth = S["StatsMonth"];
export type StatsYear = S["StatsYear"];
export type StatsYears = S["StatsYears"];
export type StatsHabits = S["StatsHabits"];
export type StatsBooks = S["StatsBooks"];
export type StatsTaste = S["StatsTaste"];
export type StatsGoal = S["StatsGoal"];

export const statsKey = ["books", "home", "stats-pages"] as const;

const common = { placeholderData: keepPreviousData, staleTime: 60_000 } as const;

export function useStatsMonth(month?: string) {
  return useQuery({
    queryKey: [...statsKey, "month", month ?? ""],
    queryFn: async () => unwrap(await api.GET("/stats/month", { params: { query: { month } } })),
    ...common,
  });
}

export function useStatsYear(year?: number) {
  return useQuery({
    queryKey: [...statsKey, "year", year ?? ""],
    queryFn: async () => unwrap(await api.GET("/stats/year", { params: { query: { year } } })),
    ...common,
  });
}

export function useStatsYears() {
  return useQuery({ queryKey: [...statsKey, "years"], queryFn: async () => unwrap(await api.GET("/stats/years")), ...common });
}

/** For the pages below a year of 0 is all years. */
export function useStatsHabits(year?: number) {
  return useQuery({
    queryKey: [...statsKey, "habits", year ?? ""],
    queryFn: async () => unwrap(await api.GET("/stats/habits", { params: { query: { year } } })),
    ...common,
  });
}

export function useStatsBooks(year?: number) {
  return useQuery({
    queryKey: [...statsKey, "books", year ?? ""],
    queryFn: async () => unwrap(await api.GET("/stats/books", { params: { query: { year } } })),
    ...common,
  });
}

export function useStatsTaste(year?: number) {
  return useQuery({
    queryKey: [...statsKey, "taste", year ?? ""],
    queryFn: async () => unwrap(await api.GET("/stats/taste", { params: { query: { year } } })),
    ...common,
  });
}

export function useStatsGoal(year?: number) {
  return useQuery({
    queryKey: [...statsKey, "goal", year ?? ""],
    queryFn: async () => unwrap(await api.GET("/stats/goal", { params: { query: { year } } })),
    ...common,
  });
}

/** Says a book was listened to, or read. A book only on Hardcover goes by its Hardcover id. */
export function useSetListened(inline?: boolean | (() => boolean)) {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The change was not saved", inline },
    mutationFn: async (v: { bookId?: number; hardcoverBookId?: number; listened: boolean }) => {
      const res = await api.PUT("/stats/listened", { body: v.bookId ? { bookId: v.bookId, listened: v.listened } : { hardcoverBookId: v.hardcoverBookId, listened: v.listened } });
      if (res.error) unwrap(res);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ["books"] }),
  });
}
