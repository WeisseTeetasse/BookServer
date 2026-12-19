// The seed of the Random sort. The server does the shuffling (the same seed
// always gives the same order); here only: when to ask for a new one.
import { useEffect, useState } from "react";
import { useLocation } from "react-router";

/** Seeds of the pages in the browser history, until the tab reloads. */
const seeds = new Map<string, number>();

/**
 * One seed per page visit: it stays while the page is open (scrolling,
 * filtering, searching), and coming back to the page with back or forward
 * finds the same order, so the restored scroll position shows the same books.
 * Opening the page anew, or reloading, shuffles again.
 */
export function useShuffleSeed(): number {
  const { key } = useLocation();
  const [seed] = useState(() => seeds.get(key) ?? Math.floor(Math.random() * 2 ** 31));
  // Filters replace the history entry (a new key) while the page stays.
  useEffect(() => {
    seeds.set(key, seed);
  }, [key, seed]);
  return seed;
}
