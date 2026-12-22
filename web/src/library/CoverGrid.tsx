// The cover grid. Virtualized by rows against the window scroll, so a library
// of any size renders only what is on screen; pages of books load as the
// grid scrolls to them, with colour placeholders until they arrive.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type DragEvent, type ReactNode } from "react";
import { PAGE_SIZE, useBookWindow, type BookFilter } from "../api/library";
import { reason } from "../api/queryClient";
import { useFailures } from "../state/failures";
import { BookTile, Empty, LoadFailed, TileFailed, TileSkeleton, type TileExtras } from "./parts";
import type { Selection } from "./selection";
import { VirtualGrid } from "./VirtualGrid";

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
  kind = "books",
  filter,
  empty,
  select,
  reorder,
}: {
  /** Which grid this is, to remember its size apart from other book grids (see VirtualGrid). */
  kind?: string;
  filter: BookFilter;
  empty?: ReactNode;
  /** Multi-select: while active, a click picks a book (shift-click picks a range). */
  select?: Selection;
  /** Drag to reorder (a manual shelf in its own order): move books before another one, or to the end. */
  reorder?: (bookIds: number[], before?: number) => void;
}) {
  // Visible books, in pages, so scrolling within a page does not re-render.
  const [pages, setPages] = useState<[number, number]>([0, 0]);
  const win = useBookWindow(filter, [pages[0] * PAGE_SIZE, pages[1] * PAGE_SIZE + PAGE_SIZE - 1]);
  const onRange = useCallback((first: number, last: number) => {
    const a = Math.floor(first / PAGE_SIZE);
    const b = Math.floor(Math.max(first, last) / PAGE_SIZE);
    setPages((p) => (p[0] === a && p[1] === b ? p : [a, b]));
  }, []);
  const fkey = JSON.stringify(filter);

  // Selecting: remember the last picked index for shift-click ranges.
  const lastPick = useRef<number | null>(null);
  useEffect(() => {
    lastPick.current = null;
  }, [fkey, select?.active]);
  // Goes up when the filter changes and when the grid goes away: indices of
  // an earlier list mean nothing in the new one.
  const listNo = useRef(0);
  useLayoutEffect(
    () => () => {
      listNo.current++;
    },
    [fkey],
  );

  /**
   * Picks every book between two indices. They may be in pages that were
   * never loaded or have scrolled out of the window, so those are loaded
   * first. By then the selection may have been cleared or stopped, or the
   * filter changed: the range is dropped. If a page fails, nothing is picked.
   */
  const pickRange = (sel: Selection, from: number, to: number) => {
    const list = listNo.current;
    const sameSelection = sel.track();
    const current = () => sameSelection() && listNo.current === list;
    win.range(from, to).then(
      (books) => {
        if (current()) sel.set(books.map((b) => b.id), true);
      },
      (e) => {
        if (!current()) return;
        if (lastPick.current === to) lastPick.current = from; // the next shift-click starts where this one did
        useFailures.getState().report({
          title: "The range was not selected",
          text: `Some of its books could not be loaded: ${reason(e)}.`,
          retry: () => current() && pickRange(sel, from, to),
        });
      },
    );
  };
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
          pickRange(select, last, index);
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

  if (win.failed) return <LoadFailed what="These books" error={win.error} retry={win.retry} />;
  if (!win.isPending && win.total === 0) return <div>{empty ?? <Empty icon="search" title="Nothing here" />}</div>;

  return (
    <VirtualGrid
      kind={kind}
      count={win.total}
      minTile={(width) => (width < 560 ? 104 : width < 1100 ? 138 : 156)}
      minCols={2}
      gapX={GAP_X}
      gapY={GAP_Y}
      estimate={(tileW) => tileW * 1.5 + CAPTION}
      className={win.isPlaceholder ? "stale" : ""}
      resetKey={fkey}
      onRange={onRange}
      itemKey={(i) => {
        const b = win.at(i);
        return b ? b.id : win.failedAt(i) ? `f${i}` : `s${i}`;
      }}
      renderItem={(i, col) => {
        const b = win.at(i);
        if (b) return <BookTile book={b} x={extras(b.id, i)} />;
        // One message per row of a failed page; the other tiles stay quiet.
        if (win.failedAt(i)) return <TileFailed onRetry={col === 0 || !win.failedAt(i - 1) ? win.retry : undefined} />;
        return <TileSkeleton />;
      }}
    />
  );
}
