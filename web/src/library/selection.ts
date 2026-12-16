// Multi-select in a cover grid: which books are picked, and whether the grid
// is in select mode. One per page; the grid and the action bar share it.
import { useCallback, useMemo, useState } from "react";

export type Selection = ReturnType<typeof useSelection>;

export function useSelection() {
  const [active, setActive] = useState(false);
  const [ids, setIds] = useState<ReadonlySet<number>>(new Set());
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
    setActive(false);
    setIds(new Set());
  }, []);
  const clear = useCallback(() => setIds(new Set()), []);
  return useMemo(() => ({ active, ids, set, toggle, start, stop, clear }), [active, ids, set, toggle, start, stop, clear]);
}
