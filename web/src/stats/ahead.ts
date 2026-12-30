// The Stats pages' answers, fetched a moment before the click: when the mouse
// rests on a link, or a finger touches it. Each page then opens with its
// figures instead of waiting for the server.
import { useEffect, useRef, type PointerEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useLocation } from "react-router";
import { statsQueries } from "../api/stats";

/** The month in the address; undefined: this month. */
export function monthIn(params: URLSearchParams): string | undefined {
  const m = params.get("month");
  return m && /^\d{4}-(0[1-9]|1[0-2])$/.test(m) ? m : undefined;
}

/** The year in the address; undefined: this year, 0: all years. */
export function yearIn(params: URLSearchParams): number | undefined {
  const y = params.get("year");
  return y && /^\d{1,4}$/.test(y) ? Number(y) : undefined;
}

/** A mouse only passing over a link asks for nothing. */
export const REST_MS = 40;

/** Fetches what the page at an address shows, unless it is there and fresh. */
export function useFetchAhead() {
  const qc = useQueryClient();
  return (pathname: string, search: string) => {
    const params = new URLSearchParams(search);
    const [month, year] = [monthIn(params), yearIn(params)];
    switch (pathname) {
      case "/stats":
      case "/stats/recap":
        return qc.prefetchQuery(statsQueries.month(month));
      case "/stats/year":
        return year === 0 ? qc.prefetchQuery(statsQueries.years()) : qc.prefetchQuery(statsQueries.year(year));
      case "/stats/habits":
        return qc.prefetchQuery(statsQueries.habits(year));
      case "/stats/books":
        return qc.prefetchQuery(statsQueries.books(year));
      case "/stats/taste":
        return qc.prefetchQuery(statsQueries.taste(year));
      case "/stats/goal":
        return qc.prefetchQuery(statsQueries.goal(year));
    }
  };
}

/** Props for a link to a Stats page; without a path, to this page in another period. `also`: what else to load then. */
export function useAhead(also?: () => void) {
  const fetchPage = useFetchAhead();
  const fetch = (pathname: string, search: string) => {
    also?.();
    void fetchPage(pathname, search);
  };
  const here = useLocation().pathname;
  const timer = useRef<number | undefined>(undefined);
  const stop = () => window.clearTimeout(timer.current);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  return (search: string, pathname = here) => ({
    onPointerEnter: (e: PointerEvent) => {
      stop();
      if (e.pointerType === "mouse") timer.current = window.setTimeout(() => fetch(pathname, search), REST_MS);
      else fetch(pathname, search);
    },
    onPointerLeave: stop,
  });
}
