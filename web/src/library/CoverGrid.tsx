// The cover grid. Virtualized by rows against the window scroll, so a library
// of any size renders only what is on screen; pages of books load as the
// grid scrolls to them, with colour placeholders until they arrive.
import { useEffect, useLayoutEffect, useRef, useState, type DragEvent, type ReactNode } from "react";
import { useWindowVirtualizer } from "@tanstack/react-virtual";
import { PAGE_SIZE, useBookWindow, type BookFilter } from "../api/library";
import { BookTile, Empty, TileSkeleton, useWidth, type TileExtras } from "./parts";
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

  const extras = (id: number, index: number): TileExtras | undefined => {
    const x: TileExtras = {};
    if (select?.active) {
      x.selected = select.ids.has(id);
      x.onSelect = (e) => {
        const last = lastPick.current;
        if (e.shiftKey && last !== null && last !== index) {
          const ids: number[] = [];
          for (let i = Math.min(last, index); i <= Math.max(last, index); i++) {
            const b = win.at(i);
            if (b) ids.push(b.id);
          }
          select.set(ids, true);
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
          // "After this book" is "before the next one that is not being moved".
          let before: number | undefined = id;
          if (after) {
            before = undefined;
            for (let i = index + 1; i < win.total; i++) {
              const b = win.at(i);
              if (!b) break;
              if (!ids.includes(b.id)) {
                before = b.id;
                break;
              }
            }
          }
          if (before !== undefined && ids.includes(before)) return;
          reorder(ids, before);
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
              const b = win.at(first + k);
              return b ? <BookTile key={b.id} book={b} x={extras(b.id, first + k)} /> : <TileSkeleton key={`s${first + k}`} />;
            })}
          </div>
        );
      })}
    </div>
  );
}
