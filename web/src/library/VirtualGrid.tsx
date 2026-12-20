// One grid for every long list of cards: the library's books, authors and
// series. Virtualized by rows against the window scroll, so only the rows on
// screen (and a few around them) are in the page, however long the list.
//
// Columns come from the grid's real width; the row height is measured from
// the rendered rows (all rows of a grid are the same height), and remembered,
// so coming back to a list (Back) lays it out at its real height at once and
// the router can put the page back where it was.
import { Fragment, useEffect, useLayoutEffect, useRef, useState, type Key, type ReactNode } from "react";
import { observeWindowOffset, useWindowVirtualizer, type Virtualizer } from "@tanstack/react-virtual";

/** How many columns of at least `minTile` fit in `width`, and how wide each is. */
export function gridColumns(width: number, minTile: number, gapX: number, minCols = 1) {
  const cols = Math.max(minCols, Math.floor((width + gapX) / (minTile + gapX)));
  const tileW = width > 0 ? (width - gapX * (cols - 1)) / cols : minTile;
  return { cols, tileW };
}

// Per kind of grid: the last width it had and the row height measured at a
// tile width. Kept for the life of the page, so a grid that mounts again
// starts at its real size instead of a guess.
const lastWidth = new Map<string, number>();
const rowHeights = new Map<string, number>();
const heightKey = (kind: string, tileW: number) => `${kind}:${Math.round(tileW)}`;

/**
 * Follows the window's scroll, and also says where the window is when the
 * grid starts following it. A grid in a kept Library tab stops following
 * while hidden; when it shows again the window may have moved (the router
 * puts a new page at the top) without a scroll event to tell it, and it would
 * show the rows of its old place, leaving the screen blank until a scroll.
 */
function followWindow(inst: Virtualizer<Window, Element>, cb: (offset: number, isScrolling: boolean) => void) {
  const stop = observeWindowOffset(inst, cb);
  if (inst.scrollOffset !== window.scrollY) cb(window.scrollY, false);
  return stop;
}

/** Forgets remembered widths and row heights (for tests). */
export function resetGridMemory() {
  lastWidth.clear();
  rowHeights.clear();
}

export type VirtualGridProps = {
  /** Names the kind of card, to remember its row height ("books", "authors"…). */
  kind: string;
  count: number;
  /** The narrowest a card may be, at a given grid width. */
  minTile: number | ((width: number) => number);
  gapX: number;
  gapY: number;
  minCols?: number;
  /** A first guess of a row's height (without the gap) until one is measured. */
  estimate: (tileW: number) => number;
  /** One card; `column` is its place in its row, from 0. */
  renderItem: (index: number, column: number) => ReactNode;
  itemKey?: (index: number) => Key;
  className?: string;
  /** When this changes (a new filter or sort), the page goes back to the top of the grid. */
  resetKey?: string;
  /** Called with the first and last index that are rendered. */
  onRange?: (first: number, last: number) => void;
};

export function VirtualGrid({
  kind,
  count,
  minTile,
  gapX,
  gapY,
  minCols = 1,
  estimate,
  renderItem,
  itemKey,
  className = "",
  resetKey,
  onRange,
}: VirtualGridProps) {
  const ref = useRef<HTMLDivElement>(null);

  // Width: until the grid has measured itself, the width it had last time
  // (or the window's), so the first render already has the right columns.
  const [measured, setMeasured] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    setMeasured(el.clientWidth);
    const ro = new ResizeObserver(([e]) => setMeasured(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const width = measured || lastWidth.get(kind) || (typeof window === "undefined" ? 0 : window.innerWidth);
  useEffect(() => {
    if (measured) lastWidth.set(kind, measured);
  }, [kind, measured]);

  const min = typeof minTile === "function" ? minTile(width) : minTile;
  const { cols, tileW } = gridColumns(width, min, gapX, minCols);
  const hk = heightKey(kind, tileW);
  const [, bump] = useState(0);
  const rowH = rowHeights.get(hk) ?? Math.round(estimate(tileW) + gapY);
  const rows = Math.ceil(count / cols);

  // Where the grid starts on the page. Moves when anything above it changes
  // height (the header or the toolbar wrapping onto two lines), so watch those.
  const [margin, setMargin] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el) setMargin(el.getBoundingClientRect().top + window.scrollY);
  });
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const update = () => setMargin(el.getBoundingClientRect().top + window.scrollY);
    const ro = new ResizeObserver(update);
    for (let n: Element | null = el; n && n !== document.body; n = n.parentElement) {
      for (let s = n.previousElementSibling; s; s = s.previousElementSibling) ro.observe(s);
    }
    return () => ro.disconnect();
  }, []);

  const v = useWindowVirtualizer({
    count: rows,
    estimateSize: () => rowH,
    overscan: 3,
    scrollMargin: margin,
    initialOffset: () => (typeof window === "undefined" ? 0 : window.scrollY),
    observeElementOffset: followWindow,
    // The grid never moves the page itself: every row has the same height, so
    // it needs no scroll adjustments, and the router restores scroll positions
    // on Back and Forward (the virtualizer would otherwise reset it on mount).
    scrollToFn: () => {},
    onChange: (inst) => {
      if (!onRange) return;
      const items = inst.getVirtualItems();
      if (!items.length) return;
      onRange(items[0].index * cols, Math.min(count, (items[items.length - 1].index + 1) * cols) - 1);
    },
  });
  useLayoutEffect(() => {
    v.measure();
  }, [rowH, cols, v]);

  // Measure the rendered rows: the tallest is the height of every row. A row
  // that measures 0 (not laid out, e.g. hidden) says nothing.
  const rowEls = useRef(new Set<HTMLDivElement>());
  const remeasure = () => {
    let h = 0;
    for (const el of rowEls.current) h = Math.max(h, el.getBoundingClientRect().height);
    if (h > 0 && Math.round(h) !== rowHeights.get(hk)) {
      rowHeights.set(hk, Math.round(h));
      bump((n) => n + 1);
    }
  };
  useLayoutEffect(remeasure);
  // Rows also change height without a render here: covers and fonts loading.
  useLayoutEffect(() => {
    const ro = new ResizeObserver(remeasure);
    for (const el of rowEls.current) ro.observe(el);
    return () => ro.disconnect();
  });

  // A new filter or sort starts at the top of the grid (not on first mount,
  // where the router restores the scroll position).
  const lastKey = useRef(resetKey);
  useEffect(() => {
    if (lastKey.current === resetKey) return;
    lastKey.current = resetKey;
    if (window.scrollY > margin) window.scrollTo({ top: Math.max(0, margin - 120) });
  }, [resetKey, margin]);

  return (
    <div
      ref={ref}
      className={`grid-v ${className}`}
      style={{ height: v.getTotalSize(), ["--tile" as string]: `${tileW}px` }}
    >
      {v.getVirtualItems().map((row) => {
        const first = row.index * cols;
        const n = Math.min(cols, count - first);
        return (
          <div
            key={row.key}
            ref={(el) => {
              if (el) rowEls.current.add(el);
              return () => {
                if (el) rowEls.current.delete(el);
              };
            }}
            className="grid-row"
            style={{
              transform: `translateY(${row.start - v.options.scrollMargin}px)`,
              gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))`,
              columnGap: gapX,
              paddingBottom: gapY,
            }}
          >
            {Array.from({ length: n }, (_, k) => (
              <Fragment key={itemKey ? itemKey(first + k) : first + k}>{renderItem(first + k, k)}</Fragment>
            ))}
          </div>
        );
      })}
    </div>
  );
}
