// The cover grid. Virtualized by rows against the window scroll, so a library
// of any size renders only what is on screen; pages of books load as the
// grid scrolls to them, with colour placeholders until they arrive.
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useWindowVirtualizer } from "@tanstack/react-virtual";
import { PAGE_SIZE, useBookWindow, type BookFilter } from "../api/library";
import { BookTile, Empty, TileSkeleton, useWidth } from "./parts";

const GAP_X = 22;
const GAP_Y = 30;
const CAPTION = 46; // title + one line under it

export function CoverGrid({ filter, empty }: { filter: BookFilter; empty?: ReactNode }) {
  const [ref, width] = useWidth<HTMLDivElement>();
  const minTile = width < 560 ? 104 : width < 1100 ? 138 : 156;
  const cols = Math.max(2, Math.floor((width + GAP_X) / (minTile + GAP_X)));
  const tileW = width ? (width - GAP_X * (cols - 1)) / cols : minTile;
  const rowH = Math.round(tileW * 1.5 + CAPTION + GAP_Y);

  // Visible books, in pages, so scrolling within a page does not re-render.
  const [pages, setPages] = useState<[number, number]>([0, 0]);
  const win = useBookWindow(filter, [pages[0] * PAGE_SIZE, pages[1] * PAGE_SIZE + PAGE_SIZE - 1]);
  const rows = Math.ceil(win.total / cols);

  const [margin, setMargin] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el) setMargin(el.getBoundingClientRect().top + window.scrollY);
  });

  const v = useWindowVirtualizer({
    count: rows,
    estimateSize: () => rowH,
    overscan: 3,
    scrollMargin: margin,
    // The grid never moves the page itself: rows have a fixed height, so it
    // needs no scroll adjustments, and the router restores scroll positions
    // on back/forward (the virtualizer would otherwise reset it on mount).
    scrollToFn: () => {},
    onChange: (inst) => {
      const items = inst.getVirtualItems();
      if (!items.length) return;
      const a = Math.floor((items[0].index * cols) / PAGE_SIZE);
      const b = Math.floor(((items[items.length - 1].index + 1) * cols - 1) / PAGE_SIZE);
      setPages((p) => (p[0] === a && p[1] === b ? p : [a, b]));
    },
  });
  useLayoutEffect(() => {
    v.measure();
  }, [rowH, cols, v]);

  // A new filter or sort starts at the top of the grid (not on first mount,
  // where the router restores the scroll position).
  const fkey = JSON.stringify(filter);
  const lastKey = useRef(fkey);
  useEffect(() => {
    if (lastKey.current === fkey) return;
    lastKey.current = fkey;
    if (window.scrollY > margin) window.scrollTo({ top: Math.max(0, margin - 120) });
  }, [fkey, margin]);

  if (win.isError) return <p className="error">{String(win.error)}</p>;
  if (!win.isPending && win.total === 0) {
    return <div ref={ref}>{empty ?? <Empty icon="search" title="Nothing here" />}</div>;
  }

  return (
    <div
      ref={ref}
      className={`grid-v ${win.isPlaceholder ? "stale" : ""}`}
      style={{ height: v.getTotalSize(), ["--tile" as string]: `${tileW}px` }}
    >
      {v.getVirtualItems().map((row) => {
        const first = row.index * cols;
        const n = Math.min(cols, win.total - first);
        return (
          <div
            key={row.key}
            className="grid-row"
            style={{
              transform: `translateY(${row.start - v.options.scrollMargin}px)`,
              gridTemplateColumns: `repeat(${cols}, 1fr)`,
              columnGap: GAP_X,
            }}
          >
            {Array.from({ length: n }, (_, k) => {
              const b = win.at(first + k);
              return b ? <BookTile key={b.id} book={b} /> : <TileSkeleton key={`s${first + k}`} />;
            })}
          </div>
        );
      })}
    </div>
  );
}
