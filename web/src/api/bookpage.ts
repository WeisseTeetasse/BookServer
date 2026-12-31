// The book page's own data (feat/bookpage): reading figures and related books.
// Everything is worked out by the server; the page only formats it.
import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import type { components } from "./schema";
import { keys } from "./keys";

export type BookStats = components["schemas"]["BookStats"];
export type BookRelated = components["schemas"]["BookRelated"];
export type RelatedGroup = components["schemas"]["RelatedGroup"];

export function useBookStats(id: number) {
  return useQuery({
    queryKey: keys.bookStats(id),
    queryFn: async () => unwrap(await api.GET("/books/{bookId}/stats", { params: { path: { bookId: id } } })),
  });
}

export function useBookRelated(id: number) {
  return useQuery({
    queryKey: keys.bookRelated(id),
    queryFn: async () => unwrap(await api.GET("/books/{bookId}/related", { params: { path: { bookId: id } } })),
  });
}

/** "4 h 10", "4 h 05", "9 h", "45 min". */
export function fmtMinutes(m: number): string {
  if (m < 60) return `${Math.max(1, Math.round(m))} min`;
  const h = Math.floor(m / 60);
  const r = Math.round(m % 60);
  return r ? `${h} h ${String(r).padStart(2, "0")}` : `${h} h`;
}

/** A server day (YYYY-MM-DD) as "8 Dec", with the year when it is not this year's. */
export function fmtDay(d: string, now = new Date()): string {
  const [y, m, day] = d.split("-").map(Number);
  const dt = new Date(y, m - 1, day);
  return dt.toLocaleDateString("en-GB", y === now.getFullYear() ? { day: "numeric", month: "short" } : { day: "numeric", month: "short", year: "numeric" });
}

/** A server day, or the local day of a time, as "Sat 10 Oct", with the year when it is not this year's. */
export function fmtDayLong(d: string, now = new Date()): string {
  const [y, m, day] = d.split("-").map(Number);
  const dt = d.length === 10 ? new Date(y, m - 1, day) : new Date(d);
  const year = dt.getFullYear() === now.getFullYear() ? undefined : "numeric";
  return dt.toLocaleDateString("en-GB", { weekday: "short", day: "numeric", month: "short", year }).replace(",", "");
}

/** Pages per day as shown: whole numbers, one decimal below 10. */
export function fmtPace(p: number): string {
  return p >= 10 ? String(Math.round(p)) : String(Math.round(p * 10) / 10);
}
