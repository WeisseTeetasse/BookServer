// The widget board: a 12-column grid (6 or 2 on narrow screens) that packs
// widgets in list order. While arranging, tiles can be dragged to reorder,
// resized from the corner, dragged onto the tray to remove, and new ones
// dragged up from the tray. Everything that moves is animated (FLIP).
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal, flushSync } from "react-dom";
import { Icon } from "../components/Icon";
import { widgetDefs, widgetList } from "../widgets/registry";
import type { WidgetOpts } from "../widgets/types";
import { fitSize, limits, makeItem, type HomeLayoutApi, type LayoutItem } from "./layout";
import { SettingsPopover } from "./SettingsPopover";
import { TileTools, WidgetBody, effectiveW, tileStyle } from "./WidgetFrame";

const DRAG_THRESHOLD = 5;

/** Widgets the board keeps after the grid, full width and as tall as their content (see WidgetDef.place). */
const atBottom = (it: { type: string }) => widgetDefs[it.type]?.place === "bottom";

type Drag = {
  id: string;
  ox: number; // pointer offset inside the ghost
  oy: number;
  x: number;
  y: number;
  ignore: string | null; // last tile we swapped with (prevents flicker)
  overBin: boolean;
  raf: number;
  landing: boolean;
};

function useColumns(ref: React.RefObject<HTMLElement | null>) {
  const [cols, setCols] = useState(12);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const w = el.clientWidth;
      setCols(w < 540 ? 2 : w < 860 ? 6 : 12);
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [ref]);
  return cols;
}

/** Animates tiles from where they were to where they are after a render (not when the column count changes). */
function useFlip(ref: React.RefObject<HTMLElement | null>, skip: string | null, cols: number) {
  const prev = useRef(new Map<string, { x: number; y: number }>());
  const prevSize = useRef("");
  useLayoutEffect(() => {
    const root = ref.current;
    if (!root) return;
    // After a window resize the old positions are stale: just record the new ones.
    const size = `${cols}:${root.clientWidth}`;
    const animate = prevSize.current === size;
    prevSize.current = size;
    const next = new Map<string, { x: number; y: number }>();
    root.querySelectorAll<HTMLElement>(":scope > [data-wid]").forEach((el) => {
      const id = el.dataset.wid!;
      const pos = { x: el.offsetLeft, y: el.offsetTop };
      next.set(id, pos);
      const p = prev.current.get(id);
      if (!animate || !p || id === skip || (p.x === pos.x && p.y === pos.y)) return;
      el.animate([{ transform: `translate(${p.x - pos.x}px, ${p.y - pos.y}px)` }, { transform: "none" }], {
        duration: 240,
        easing: "cubic-bezier(.2,.8,.2,1)",
      });
    });
    prev.current = next;
  });
}

function gridMetrics(root: HTMLElement, cols: number) {
  const st = getComputedStyle(root);
  const gap = parseFloat(st.columnGap) || 0;
  const rowH = parseFloat(st.gridAutoRows) || 76;
  const colW = (root.clientWidth - gap * (cols - 1)) / cols;
  return { gap, rowH, colW };
}

function move<T>(list: T[], from: number, to: number) {
  const next = list.slice();
  const [x] = next.splice(from, 1);
  next.splice(to, 0, x);
  return next;
}

export function Board({
  layout,
  arranging,
  setArranging,
}: {
  layout: HomeLayoutApi;
  arranging: boolean;
  setArranging: (on: boolean) => void;
}) {
  const items = layout.items ?? [];
  const setLayout = layout.set;
  const boardRef = useRef<HTMLDivElement>(null);
  const trayRef = useRef<HTMLDivElement>(null);
  const ghostRef = useRef<HTMLDivElement>(null);
  const cols = useColumns(boardRef);

  const itemsRef = useRef(items);
  itemsRef.current = items;

  const [dragId, setDragId] = useState<string | null>(null);
  const [overBin, setOverBin] = useState(false);
  const [resizing, setResizing] = useState<string | null>(null);
  const [popover, setPopover] = useState<{ id: string; anchor: DOMRect } | null>(null);
  const [entering, setEntering] = useState<string | null>(null);
  const drag = useRef<Drag | null>(null);

  useFlip(boardRef, resizing, cols);

  // ---------- simple changes ----------
  // Both keep itemsRef current at once, so handlers that run before the next render see the change.
  const live = useCallback(
    (next: LayoutItem[]) => {
      itemsRef.current = next;
      setLayout(next);
    },
    [setLayout],
  );
  const commit = useCallback(
    (next: LayoutItem[]) => {
      itemsRef.current = next;
      setLayout(next, true);
    },
    [setLayout],
  );

  const setOpts = useCallback(
    (id: string, patch: WidgetOpts) =>
      commit(itemsRef.current.map((x) => (x.id === id ? { ...x, opts: { ...x.opts, ...patch } } : x))),
    [commit],
  );

  const remove = useCallback(
    (id: string) => {
      setPopover((p) => (p?.id === id ? null : p));
      commit(itemsRef.current.filter((x) => x.id !== id));
    },
    [commit],
  );

  const add = useCallback(
    (type: string, persist: boolean) => {
      const it = makeItem(type);
      const next = [...itemsRef.current, it];
      itemsRef.current = next;
      setLayout(next, persist);
      setEntering(it.id);
      return it;
    },
    [setLayout],
  );

  useEffect(() => {
    if (!entering) return;
    const t = window.setTimeout(() => setEntering(null), 450);
    return () => window.clearTimeout(t);
  }, [entering]);

  // ---------- drag to reorder ----------
  const placeGhost = () => {
    const d = drag.current;
    const g = ghostRef.current;
    if (!d || !g || d.landing) return;
    g.style.transform = `translate(${d.x - d.ox}px, ${d.y - d.oy}px) rotate(1.2deg) scale(1.02)`;
  };

  const hitTest = () => {
    const d = drag.current;
    const root = boardRef.current;
    if (!d || !root) return;
    const under = document.elementFromPoint(d.x, d.y);
    const over = !!(under && trayRef.current?.contains(under));
    if (over !== d.overBin) {
      d.overBin = over;
      setOverBin(over);
    }
    const tile = under?.closest<HTMLElement>("[data-wid]");
    if (!tile || tile.parentElement !== root || tile.dataset.wid === d.id) {
      d.ignore = null;
      return;
    }
    const target = tile.dataset.wid!;
    if (target === d.ignore) return;
    const list = itemsRef.current;
    const from = list.findIndex((x) => x.id === d.id);
    const to = list.findIndex((x) => x.id === target);
    if (from < 0 || to < 0) return;
    d.ignore = target;
    live(move(list, from, to));
  };

  const autoScroll = () => {
    const d = drag.current;
    if (!d || d.landing) return;
    const edge = 70;
    const h = window.innerHeight;
    const sc = document.scrollingElement ?? document.documentElement;
    if (d.y < edge) sc.scrollTop -= (edge - d.y) / 4;
    else if (d.y > h - edge - 130 && !d.overBin) sc.scrollTop += (d.y - (h - edge - 130)) / 6;
    if (d.y < edge || d.y > h - edge - 130) hitTest();
    d.raf = requestAnimationFrame(autoScroll);
  };

  const onDragMove = (e: PointerEvent) => {
    const d = drag.current;
    if (!d || d.landing) return;
    d.x = e.clientX;
    d.y = e.clientY;
    placeGhost();
    hitTest();
  };

  const endDrag = () => {
    const d = drag.current;
    if (!d || d.landing) return;
    window.removeEventListener("pointermove", onDragMove);
    window.removeEventListener("pointerup", endDrag);
    window.removeEventListener("pointercancel", endDrag);
    cancelAnimationFrame(d.raf);
    hitTest(); // the pointer may have jumped since the last move
    document.body.classList.remove("home-dragging");
    d.landing = true;
    const g = ghostRef.current;
    const finish = () => {
      drag.current = null;
      setDragId(null);
      setOverBin(false);
    };
    if (d.overBin) {
      if (g) g.animate([{ opacity: 1 }, { opacity: 0, transform: g.style.transform + " scale(.85)" }], { duration: 160, fill: "forwards" });
      window.setTimeout(finish, 160);
      remove(d.id);
      return;
    }
    commit(itemsRef.current);
    const hole = boardRef.current?.querySelector<HTMLElement>(`:scope > [data-wid="${d.id}"]`);
    if (g && hole) {
      const r = hole.getBoundingClientRect();
      g.style.transition = "transform .2s cubic-bezier(.2,.8,.2,1)";
      g.style.transform = `translate(${r.left}px, ${r.top}px)`;
      window.setTimeout(finish, 200);
    } else finish();
  };

  const beginDrag = (id: string, x: number, y: number, fresh: boolean) => {
    const root = boardRef.current;
    if (!root || drag.current) return;
    setPopover(null);
    const it = itemsRef.current.find((i) => i.id === id);
    if (!it) return;
    const el = root.querySelector<HTMLElement>(`:scope > [data-wid="${id}"]`);
    let rect: { left: number; top: number; width: number; height: number };
    if (el && !fresh) rect = el.getBoundingClientRect();
    else {
      const m = gridMetrics(root, cols);
      const w = effectiveW(it.w, cols);
      const width = w * m.colW + (w - 1) * m.gap;
      const height = it.h * m.rowH + (it.h - 1) * m.gap;
      rect = { left: x - Math.min(width / 2, 160), top: y - 28, width, height };
    }
    drag.current = { id, ox: x - rect.left, oy: y - rect.top, x, y, ignore: null, overBin: false, raf: 0, landing: false };
    const g = ghostRef.current;
    ghostSize.current = { width: rect.width, height: rect.height };
    if (g) g.style.transition = "";
    setDragId(id);
    document.body.classList.add("home-dragging");
    window.addEventListener("pointermove", onDragMove);
    window.addEventListener("pointerup", endDrag);
    window.addEventListener("pointercancel", endDrag);
    drag.current.raf = requestAnimationFrame(autoScroll);
    hitTest();
  };
  const ghostSize = useRef({ width: 0, height: 0 });

  // The ghost mounts with the drag; put it under the pointer before the first paint.
  useLayoutEffect(() => {
    if (dragId) placeGhost();
  }, [dragId]);

  /** Start a drag once the pointer has moved a few pixels (so clicks stay clicks). */
  const armDrag = (e: React.PointerEvent, start: (ev: PointerEvent) => void, onClick?: () => void) => {
    if (e.button !== 0) return;
    e.preventDefault();
    const sx = e.clientX;
    const sy = e.clientY;
    const mv = (m: PointerEvent) => {
      if (Math.abs(m.clientX - sx) + Math.abs(m.clientY - sy) > DRAG_THRESHOLD) {
        stop();
        start(m);
      }
    };
    const up = () => {
      stop();
      onClick?.();
    };
    const stop = () => {
      window.removeEventListener("pointermove", mv);
      window.removeEventListener("pointerup", up);
    };
    window.addEventListener("pointermove", mv);
    window.addEventListener("pointerup", up);
  };

  const onTilePointerDown = (e: React.PointerEvent, id: string) => {
    const t = e.target as HTMLElement;
    if (t.closest(".w-resize, [data-wtool], .w-tools button:not(.w-grip)")) return;
    if (!arranging && !t.closest(".w-grip")) return;
    armDrag(e, (m) => beginDrag(id, m.clientX, m.clientY, false));
  };

  // ---------- keyboard: move with arrows, resize with Shift + arrows ----------
  const onGripKey = (e: React.KeyboardEvent, id: string) => {
    const list = itemsRef.current;
    const i = list.findIndex((x) => x.id === id);
    const it = list[i];
    if (!it) return;
    const dx = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    const dy = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
    if (!dx && !dy) {
      if (e.key === "Delete" || e.key === "Backspace") remove(id);
      return;
    }
    e.preventDefault();
    if (e.shiftKey) {
      const s = fitSize(it.type, it.w + dx, it.h + dy);
      commit(list.map((x) => (x.id === id ? { ...x, ...s } : x)));
    } else {
      const to = Math.max(0, Math.min(list.length - 1, i + (dx || dy)));
      if (to !== i) commit(move(list, i, to));
    }
    requestAnimationFrame(() =>
      boardRef.current?.querySelector<HTMLElement>(`:scope > [data-wid="${id}"] .w-grip`)?.focus(),
    );
  };

  // ---------- resize from the corner ----------
  const [badge, setBadge] = useState<string>("");
  const beginResize = (e: React.PointerEvent, id: string) => {
    if (e.button !== 0) return;
    e.preventDefault();
    e.stopPropagation();
    const root = boardRef.current;
    const el = root?.querySelector<HTMLElement>(`:scope > [data-wid="${id}"]`);
    if (!root || !el) return;
    setPopover(null);
    const m = gridMetrics(root, cols);
    const it0 = itemsRef.current.find((x) => x.id === id)!;
    const l = limits(it0.type);
    setResizing(id);
    setBadge(`${it0.w} × ${it0.h}`);
    document.body.classList.add("home-resizing");
    const mv = (ev: PointerEvent) => {
      const r = el.getBoundingClientRect();
      const w = Math.max(l.minW, Math.min(l.maxW, Math.round((ev.clientX - r.left + m.gap) / (m.colW + m.gap))));
      const h = Math.max(l.minH, Math.min(l.maxH, Math.round((ev.clientY - r.top + m.gap) / (m.rowH + m.gap))));
      const cur = itemsRef.current.find((x) => x.id === id);
      if (!cur || (cur.w === w && cur.h === h)) return;
      setBadge(`${w} × ${h}`);
      live(itemsRef.current.map((x) => (x.id === id ? { ...x, w, h } : x)));
    };
    const up = () => {
      window.removeEventListener("pointermove", mv);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", up);
      document.body.classList.remove("home-resizing");
      setResizing(null);
      commit(itemsRef.current);
    };
    window.addEventListener("pointermove", mv);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", up);
  };

  // ---------- tray ----------
  const onTrayItemDown = (e: React.PointerEvent, type: string) => {
    if (atBottom({ type })) {
      const addBottom = () => {
        const it = add(type, true);
        requestAnimationFrame(() =>
          document.querySelector(`[data-wbottom="${it.id}"]`)?.scrollIntoView({ block: "start", behavior: "smooth" }),
        );
      };
      armDrag(e, addBottom, addBottom);
      return;
    }
    armDrag(
      e,
      (m) => {
        // Render the new tile now, then pick it up in the same event (before the pointer is released).
        let it: LayoutItem | undefined;
        flushSync(() => {
          it = add(type, false);
        });
        if (it) beginDrag(it.id, m.clientX, m.clientY, true);
      },
      () => {
        const it = add(type, true);
        requestAnimationFrame(() =>
          boardRef.current
            ?.querySelector(`:scope > [data-wid="${it.id}"]`)
            ?.scrollIntoView({ block: "nearest", behavior: "smooth" }),
        );
      },
    );
  };

  // Esc leaves arranging (or closes the settings popover first).
  useEffect(() => {
    if (!arranging) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || drag.current) return;
      if (popover) setPopover(null);
      else setArranging(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [arranging, popover, setArranging]);

  useEffect(() => {
    document.body.classList.toggle("home-arranging", arranging);
    return () => document.body.classList.remove("home-arranging");
  }, [arranging]);

  const gridItems = items.filter((x) => !atBottom(x));
  const bottomItems = items.filter(atBottom);
  const dragItem = dragId ? items.find((x) => x.id === dragId) : undefined;
  const popItem = popover ? items.find((x) => x.id === popover.id) : undefined;
  const onBoard = new Set(items.map((x) => x.type));
  const available = widgetList.filter((d) => d.multi || !onBoard.has(d.type));

  return (
    <>
      <div
        ref={boardRef}
        className={`board ${arranging ? "arranging" : ""} ${items.length === 0 ? "empty" : ""}`}
        data-cols={cols}
        style={{ "--cols": cols } as React.CSSProperties}
      >
        {gridItems.map((it) => (
          <section
            key={it.id}
            data-wid={it.id}
            className={[
              "w",
              `w-${it.type}`,
              it.id === dragId ? "w-hole" : "",
              it.id === resizing ? "w-sizing" : "",
              it.id === entering ? "w-in" : "",
              it.id === popover?.id ? "w-popped" : "",
            ].join(" ")}
            style={tileStyle(it, cols)}
            onPointerDown={(e) => onTilePointerDown(e, it.id)}
          >
            <WidgetBody item={it} cols={cols} arranging={arranging} setOpts={setOpts} />
            <TileTools
              item={it}
              onGripKey={(e) => onGripKey(e, it.id)}
              onSettings={(e) => {
                const anchor = e.currentTarget.getBoundingClientRect();
                setPopover((p) => (p?.id === it.id ? null : { id: it.id, anchor }));
              }}
              onRemove={() => remove(it.id)}
            />
            {cols === 12 && (
              <button
                className="w-resize"
                title="Drag to resize"
                aria-label="Resize"
                onPointerDown={(e) => beginResize(e, it.id)}
              >
                <Icon name="resize" size={15} stroke={2.2} />
              </button>
            )}
            {it.id === resizing && <span className="w-size">{badge}</span>}
          </section>
        ))}
        {items.length === 0 && (
          <div className="board-empty">
            <b>Your home is empty</b>
            <span>Add widgets from the tray to make it yours.</span>
            {!arranging && (
              <button className="hbtn dark" onClick={() => setArranging(true)}>
                <Icon name="plus" size={16} stroke={2.4} /> Add widgets
              </button>
            )}
          </div>
        )}
      </div>

      {bottomItems.map((it) => (
        <section
          key={it.id}
          data-wbottom={it.id}
          className={["w", "w-bottom", `w-${it.type}`, arranging ? "arranging" : "", it.id === entering ? "w-in" : "", it.id === popover?.id ? "w-popped" : ""].join(" ")}
          style={tileStyle(it, cols)}
        >
          <WidgetBody item={it} cols={cols} arranging={arranging} setOpts={setOpts} />
          <TileTools
            item={it}
            onSettings={(e) => {
              const anchor = e.currentTarget.getBoundingClientRect();
              setPopover((p) => (p?.id === it.id ? null : { id: it.id, anchor }));
            }}
            onRemove={() => remove(it.id)}
          />
        </section>
      ))}

      {dragItem &&
        createPortal(
          <div
            ref={ghostRef}
            className={`w w-ghost w-${dragItem.type} ${overBin ? "w-ghost-bin" : ""}`}
            style={{ ...tileStyle(dragItem, cols), ...ghostSize.current }}
            aria-hidden="true"
          >
            <WidgetBody item={dragItem} cols={cols} arranging setOpts={setOpts} />
          </div>,
          document.body,
        )}

      {popItem &&
        popover &&
        createPortal(
          <SettingsPopover
            item={popItem}
            anchor={popover.anchor}
            available={widgetList.filter((d) => d.type !== popItem.type && (d.multi || !onBoard.has(d.type)))}
            onClose={() => setPopover(null)}
            onOpts={(patch) => setOpts(popItem.id, patch)}
            onSize={(w, h) => commit(itemsRef.current.map((x) => (x.id === popItem.id ? { ...x, ...fitSize(x.type, w, h) } : x)))}
            onSwap={(type) =>
              commit(itemsRef.current.map((x) => (x.id === popItem.id ? makeItem(type, { id: x.id, w: x.w, h: x.h }) : x)))
            }
            onRemove={() => remove(popItem.id)}
          />,
          document.body,
        )}

      {createPortal(
        <div
          ref={trayRef}
          className={`arrange-tray ${arranging ? "open" : ""} ${dragId ? "dragging" : ""} ${overBin ? "over" : ""}`}
          aria-hidden={!arranging}
          inert={!arranging}
        >
          <div className="at-head">
            <b>Widgets</b>
            <span className="at-hint">
              Drag a widget onto the page or click to add it. Drag a tile down here to put it away. Pull a corner to
              resize.
            </span>
            <span className="grow" />
            <button className="hbtn ghost" onClick={layout.reset}>
              Reset
            </button>
            <button className="hbtn dark" onClick={() => setArranging(false)}>
              <Icon name="check" size={16} stroke={2.4} /> Done
            </button>
          </div>
          <div className="at-gallery">
            {available.length === 0 && <span className="at-none">Every widget is on the page.</span>}
            {available.map((d) => (
              <button
                key={d.type}
                className="at-item"
                title={d.desc}
                onPointerDown={(e) => onTrayItemDown(e, d.type)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    add(d.type, true);
                  }
                }}
              >
                <span className="at-ic">
                  <Icon name={d.icon} size={19} />
                </span>
                <span className="at-t">
                  <b>{d.name}</b>
                  <small>{d.desc}</small>
                </span>
              </button>
            ))}
          </div>
          <div className="at-bin">
            <Icon name="trash" size={18} /> Drop here to put it away
          </div>
        </div>,
        document.body,
      )}
    </>
  );
}

