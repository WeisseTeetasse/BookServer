// The cover grid. Virtualized by rows against the window scroll, so a library
// of any size renders only what is on screen; pages of books load as the
// grid scrolls to them, with colour placeholders until they arrive.
import { useEffect, useLayoutEffect, useRef, useState, type DragEvent, type ReactNode } from "react";
import { useWindowVirtualizer } from "@tanstack/react-virtual";
import { PAGE_SIZE, useBookWindow, type BookFilter } from "../api/library";
import { BookTile, Empty, TileFailed, TileSkeleton, useWidth, type TileExtras } from "./parts";
import type { Selection } from "./selection";

const GAP_X = 22;
const GAP_Y = 30;
const CAPTION = 46; // title + one line under it

/** Safari drags a link as a URL bubble; show the tile itself instead, held where it was grabbed. */
export function dragPreview(e: DragEvent<HTMLElement>) {
  const el = e.currentTarget;
  const r = el.getBoundingClientRect();
  e.dataTransfer.setDragImage(el, e.clientX - r.left, e.clientY - r.top);
}

export function CoverGrid({
  filter,
  empty,
  select,
  reorder,
}: {
  filter: BookFilter;
  empty?: ReactNode;
  /** Multi-select: while active, a click picks a book (shift-click picks a range). */
  select?: Selection;
  /** Drag to reorder (a manual shelf in its own order): move books before another one, or to the end. */
  reorder?: (bookIds: number[], before?: number) => void;
}) {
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

  // Selecting: remember the last picked index for shift-click ranges.
  const lastPick = useRef<number | null>(null);
  useEffect(() => {
    lastPick.current = null;
  }, [fkey, select?.active]);
  const [dropAt, setDropAt] = useState<{ id: number; after: boolean } | null>(null);
  const dragging = useRef<number[] | null>(null);

  /**
   * Where a drop puts the books, as the server's "before" (in the shelf's own,
   * ascending order; undefined = at the end), or null to do nothing. Shown in
   * descending order, "after this book" on screen is "before it" on the shelf.
   */
  const dropTarget = async (ids: number[], index: number, id: number, after: boolean): Promise<number | undefined | null> => {
    const desc = filter.order === "desc";
    if (desc ? after : !after) return ids.includes(id) ? null : id;
    // "After this book" on the shelf: before the next book that is not being
    // moved (on screen the next one, or the previous one when descending).
    const step = desc ? -1 : 1;
    for (let i = index + step; i >= 0 && i < win.total; i += step) {
      let b = win.at(i);
      if (!b) {
        try {
          b = (await win.range(i, i))[0];
        } catch {
          return null; // a neighbour we can't see is not "the end": do nothing
        }
        if (!b) return null;
      }
      if (!ids.includes(b.id)) return b.id;
    }
    return undefined;
  };

  const extras = (id: number, index: number): TileExtras | undefined => {
    const x: TileExtras = {};
    if (select?.active) {
      x.selected = select.ids.has(id);
      x.onSelect = (e) => {
        const last = lastPick.current;
        if (e.shiftKey && last !== null && last !== index) {
          // The range may reach into pages that were never loaded or have
          // scrolled out of the window: load them, so every book in it is picked.
          win.range(last, index).then(
            (books) => select.set(books.map((b) => b.id), true),
            () => {}, // the page that failed shows its own error with Try again
          );
        } else {
          select.toggle(id);
        }
        lastPick.current = index;
      };
    }
    if (reorder) {
      x.drag = {
        draggable: true,
        onDragStart: (e) => {
          const ids = select?.active && select.ids.has(id) ? [...select.ids] : [id];
          dragging.current = ids;
          e.dataTransfer.effectAllowed = "move";
          e.dataTransfer.setData("text/plain", ids.join(","));
          dragPreview(e);
        },
        onDragOver: (e) => {
          if (!dragging.current) return;
          e.preventDefault();
          const r = e.currentTarget.getBoundingClientRect();
          const after = e.clientX > r.left + r.width / 2;
          setDropAt((d) => (d && d.id === id && d.after === after ? d : { id, after }));
        },
        onDragLeave: () => setDropAt((d) => (d?.id === id ? null : d)),
        onDrop: (e) => {
          e.preventDefault();
          const ids = dragging.current;
          dragging.current = null;
          setDropAt(null);
          if (!ids) return;
          const r = e.currentTarget.getBoundingClientRect();
          const after = e.clientX > r.left + r.width / 2;
          void dropTarget(ids, index, id, after).then((t) => {
            if (t !== null) reorder(ids, t);
          });
        },
        onDragEnd: () => {
          dragging.current = null;
          setDropAt(null);
        },
      };
      if (dropAt?.id === id) x.className = dropAt.after ? "drop-after" : "drop-before";
    }
    return select?.active || reorder ? x : undefined;
  };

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
              const i = first + k;
              const b = win.at(i);
              if (b) return <BookTile key={b.id} book={b} x={extras(b.id, i)} />;
              if (win.failedAt(i)) {
                // One message per row; the other tiles of a failed page stay quiet.
                const lead = k === 0 || !win.failedAt(i - 1);
                return <TileFailed key={`f${i}`} onRetry={lead ? win.retry : undefined} />;
              }
              return <TileSkeleton key={`s${i}`} />;
            })}
          </div>
        );
      })}
    </div>
  );
}
