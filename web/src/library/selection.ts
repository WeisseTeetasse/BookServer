// Multi-select in a cover grid: which books are picked, and whether the grid
// is in select mode. One per page; the grid and the action bar share it.
import { useCallback, useMemo, useRef, useState } from "react";

export type Selection = ReturnType<typeof useSelection>;

export function useSelection() {
  const [active, setActive] = useState(false);
  const [ids, setIds] = useState<ReadonlySet<number>>(new Set());
  // Counts every clear and stop. A range still loading then belongs to a
  // selection that is gone and must not fill the new one.
  const generation = useRef(0);
  /** Call when starting something slow; the result says whether the selection is still the same one. */
  const track = useCallback(() => {
    const then = generation.current;
    return () => generation.current === then;
  }, []);
  const set = useCallback((list: number[], on: boolean) => {
    setIds((prev) => {
      const next = new Set(prev);
      for (const id of list) {
        if (on) next.add(id);
        else next.delete(id);
      }
      return next;
    });
  }, []);
  const toggle = useCallback((id: number) => setIds((prev) => {
    const next = new Set(prev);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    return next;
  }), []);
  const start = useCallback(() => setActive(true), []);
  const stop = useCallback(() => {
    generation.current++;
    setActive(false);
    setIds(new Set());
  }, []);
  const clear = useCallback(() => {
    generation.current++;
    setIds(new Set());
  }, []);
  return useMemo(() => ({ active, ids, set, toggle, start, stop, clear, track }), [active, ids, set, toggle, start, stop, clear, track]);
}
