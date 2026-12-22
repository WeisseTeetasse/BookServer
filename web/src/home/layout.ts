// The home layout: an ordered list of widgets with sizes in grid cells. The
// board packs them into full rows (packRows), so there are no x/y positions to
// keep consistent across screen widths. Stored on the server as the UI
// preference `web.home.layout` (PUT /api/prefs/web.home.layout); a copy in
// localStorage paints the board instantly on reload.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "../api/client";
import { keys } from "../api/keys";
import { usePref, useSavePref } from "../api/hooks";
import { widgetDefs } from "../widgets/registry";
import { ROW_SPAN, type WidgetOpts } from "../widgets/types";

export const LAYOUT_KEY = "web.home.layout";
const LOCAL_KEY = "bookserver:" + LAYOUT_KEY;

export interface LayoutItem {
  id: string;
  type: string;
  w: number;
  h: number;
  opts?: WidgetOpts;
}

export interface HomeLayout {
  /**
   * 3 since widget widths (Dec 2026): every grid widget is small, medium or
   * large (4, 8 or 12 of 12 columns) and one row tall. A version 2 layout is
   * upgraded in place (sizes snapped, "upnext" becomes "hclist"); a version 1
   * layout is replaced by the default once.
   */
  version: 1 | 2 | 3;
  items: LayoutItem[];
}

const VERSION = 3;

export const COLS = 12;
const MAX_H = 10;

/** The three widget widths, in columns of 12. */
export const WIDTHS = [
  { key: "s", label: "Small", short: "S", w: 4 },
  { key: "m", label: "Medium", short: "M", w: 8 },
  { key: "l", label: "Large", short: "L", w: 12 },
] as const;

/** Every grid widget is this many rows tall: one row of covers with their titles. */
export { ROW_SPAN };

/**
 * Columns a widget needs at least on a board of `cols` columns: small a third,
 * medium half, large the whole row. On 6 columns (tablets) small is half a row
 * and the others a whole one; on 2 (phones) every widget is a whole row.
 */
export function baseSpan(w: number, cols: number) {
  if (cols >= 12) return w <= 4 ? 4 : w <= 8 ? 6 : 12;
  if (cols >= 6) return w <= 4 ? 3 : 6;
  return 2;
}

/** Columns a widget can shrink to when a neighbour needs the space (WidgetDef.minWidth): a third, or all for large. */
const floorSpan = (w: number, cols: number) => (cols >= 12 && w <= 8 ? 4 : baseSpan(w, cols));

/** Columns that together are at least `px` wide (with the gaps between them), at most the whole board. */
export function colsFor(px: number, cols: number, colW: number, gap: number) {
  if (!(px > 0) || !(colW > 0)) return 0;
  return Math.min(cols, Math.ceil((px + gap) / (colW + gap)));
}

/**
 * Packs widgets into rows that are always full, in display order. A row takes
 * the next widget that still fits, also a later one if the next is too wide.
 * Columns left over go to the row's widest widget, or are shared evenly if
 * there is no single widest: S+M is a third and two thirds, S+S two halves.
 *
 * `need` gives the columns a widget's content needs at least (0: no minimum).
 * If a widget would get fewer, its neighbours give up columns, the widest
 * first, down to a third of the row. If that is not enough they don't share
 * a row.
 */
export function packRows<T extends { w: number }>(
  items: T[],
  cols: number,
  need: (item: T) => number = () => 0,
): { item: T; span: number }[] {
  const waiting = items.map((item) => ({
    item,
    span: baseSpan(item.w, cols),
    min: Math.min(cols, Math.max(floorSpan(item.w, cols), need(item))),
  }));
  const out: { item: T; span: number }[] = [];
  while (waiting.length) {
    const row: typeof waiting = [];
    let left = cols;
    let leftMin = cols;
    for (let i = 0; i < waiting.length && left > 0; ) {
      if (waiting[i].span > left || waiting[i].min > leftMin) {
        i++;
        continue;
      }
      const [x] = waiting.splice(i, 1);
      row.push(x);
      left -= x.span;
      leftMin -= x.min;
    }
    const widest = Math.max(...row.map((x) => x.span));
    const top = row.filter((x) => x.span === widest);
    const share = top.length === 1 ? top : row;
    const each = Math.floor(left / share.length);
    for (const x of share) x.span += each;
    share[0].span += left - each * share.length;
    // The row is full and its minimums fit, so while one is too narrow another has columns to spare.
    for (const x of row) {
      while (x.span < x.min) {
        const from = row.filter((y) => y.span > y.min).reduce((a, y) => (y.span > a.span ? y : a));
        from.span--;
        x.span++;
      }
    }
    out.push(...row.map(({ item, span }) => ({ item, span })));
  }
  return out;
}

/** The nearest of the three widths. */
export const snapW = (w: number) => (w <= 5 ? 4 : w <= 9 ? 8 : 12);

/** One width step wider (+1) or narrower (-1). */
export const stepW = (w: number, d: number) => WIDTHS[clamp(WIDTHS.findIndex((x) => x.w === snapW(w)) + d, 0, 2)].w;

export const DEFAULT_LAYOUT: Omit<LayoutItem, "id">[] = [
  { type: "nowreading", w: 8, h: 4 },
  { type: "goals", w: 4, h: 4 },
  { type: "hclist", w: 8, h: 4 },
  { type: "stats", w: 4, h: 4 },
  { type: "recent", w: 8, h: 4 },
  { type: "review", w: 4, h: 4 },
  { type: "uploads", w: 4, h: 4 },
  { type: "streak", w: 8, h: 4 },
  { type: "rediscover", w: 4, h: 4 },
  { type: "onthisday", w: 8, h: 4 },
  { type: "year", w: 4, h: 4 },
  { type: "highlights", w: 12, h: 4 },
  { type: "library", w: 12, h: 4 },
];

const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v));

export const newId = () => "w" + Date.now().toString(36) + Math.random().toString(36).slice(2, 6);

/** Height limits of a `place: "bottom"` widget (grid widgets are always ROW_SPAN tall). */
export function limits(type: string) {
  const s = widgetDefs[type]?.size;
  return {
    minH: s?.minH ?? 2,
    maxH: Math.min(s?.maxH ?? MAX_H, MAX_H),
  };
}

/** Pixels a widget's content needs with its current options (WidgetDef.minWidth), 0 for no minimum. */
export function minWidth(item: Pick<LayoutItem, "type" | "opts">) {
  const d = widgetDefs[item.type];
  const m = d?.minWidth;
  return (typeof m === "function" ? m({ ...d.defaults, ...item.opts }) : m) ?? 0;
}

/**
 * Grid rows a tile takes when it is `px` wide on the board right now: one row
 * (its stored height), or what the widget asks for where the board cannot
 * give it its minWidth (WidgetDef.narrowRows). Never stored.
 */
export function rowsFor(item: Pick<LayoutItem, "type" | "h" | "opts">, px: number) {
  const d = widgetDefs[item.type];
  if (!d?.narrowRows || !(px > 0) || px >= minWidth(item)) return item.h;
  return Math.max(item.h, d.narrowRows({ ...d.defaults, ...item.opts }));
}

/** Grid widgets: one of the three widths, one row tall. Bottom widgets: full width, their own height. */
export function fitSize(type: string, w: number, h: number) {
  const d = widgetDefs[type];
  if (d?.place === "bottom") {
    const l = limits(type);
    return { w: COLS, h: clamp(Math.round(h), l.minH, l.maxH) };
  }
  return { w: snapW(Math.round(w) || 4), h: ROW_SPAN };
}

/** Types renamed since a layout was stored, and how their options carry over. */
const RENAMED: Record<string, (opts: WidgetOpts) => { type: string; opts: WidgetOpts }> = {
  // "Up next" became the Hardcover list widget (Dec 2026); its list stays chosen, automatic stays automatic.
  upnext: (o) => ({ type: "hclist", opts: { source: Number(o.listId) > 0 ? `list:${Number(o.listId)}` : "" } }),
};

export function makeItem(type: string, extra?: Partial<LayoutItem>): LayoutItem {
  const d = widgetDefs[type];
  const size = fitSize(type, extra?.w ?? d.size.w, extra?.h ?? d.size.h);
  return { id: extra?.id ?? newId(), type, ...size, opts: { ...extra?.opts } };
}

/** Drops widgets this UI does not know, fixes sizes, duplicate ids and duplicate single-use widgets. */
export function normalize(list: unknown): LayoutItem[] {
  if (!Array.isArray(list)) return [];
  const seenIds = new Set<string>();
  const seenTypes = new Set<string>();
  const out: LayoutItem[] = [];
  for (const raw of list) {
    if (!raw || typeof raw !== "object") continue;
    let x = raw as Partial<LayoutItem>;
    const ren = typeof x.type === "string" && !widgetDefs[x.type] ? RENAMED[x.type] : undefined;
    if (ren) x = { ...x, ...ren(x.opts ?? {}) };
    const d = typeof x.type === "string" ? widgetDefs[x.type] : undefined;
    if (!d) continue;
    if (!d.multi && seenTypes.has(d.type)) continue;
    let id = typeof x.id === "string" && x.id ? x.id : newId();
    if (seenIds.has(id)) id = newId();
    seenIds.add(id);
    seenTypes.add(d.type);
    const opts = d.upgrade && x.opts ? d.upgrade(x.opts) : x.opts;
    out.push(makeItem(d.type, { id, w: Number(x.w) || undefined, h: Number(x.h) || undefined, opts }));
  }
  return out;
}

export const defaultItems = () => normalize(DEFAULT_LAYOUT);

function readLocal(): HomeLayout | undefined {
  try {
    const v = JSON.parse(localStorage.getItem(LOCAL_KEY) ?? "null");
    return v && Array.isArray(v.items) ? v : undefined;
  } catch {
    return undefined;
  }
}

/**
 * A layout saved here that the server has not confirmed yet (a failed save,
 * or one sent while the page closed), with the server layout it was made
 * from. It survives a reload, so the edit is never lost silently.
 */
interface Draft {
  items: LayoutItem[];
  base: LayoutItem[] | null; // null: made before the server's layout was known
}
const DRAFT_KEY = LOCAL_KEY + ".draft";

function readDraft(): Draft | undefined {
  try {
    const v = JSON.parse(localStorage.getItem(DRAFT_KEY) ?? "null");
    return v && Array.isArray(v.items) ? { items: normalize(v.items), base: Array.isArray(v.base) ? normalize(v.base) : null } : undefined;
  } catch {
    return undefined;
  }
}

function writeDraft(d: Draft | null) {
  try {
    if (d) localStorage.setItem(DRAFT_KEY, JSON.stringify(d));
    else localStorage.removeItem(DRAFT_KEY);
  } catch {
    /* storage full or disabled */
  }
}

const same = (a: LayoutItem[] | null, b: LayoutItem[] | null) => JSON.stringify(a) === JSON.stringify(b);

/** Waits before saving again after a failed save: 5 s, 15 s, 30 s, then every minute. */
const RETRY_MS = [5_000, 15_000, 30_000, 60_000];

/**
 * - `saved`: the server has what is on screen (or a save is only waiting).
 * - `failed`: the last save did not get through; it is retried by itself
 *   (and at once when the connection comes back) until `retry` or `discard`.
 * - `conflict`: while this edit was unsaved, the layout changed elsewhere;
 *   nothing is overwritten until `retry` (keep this one) or `discard` (take
 *   the other).
 */
export type LayoutSaveState = "saved" | "failed" | "conflict";

/**
 * The board's working copy of the layout.
 * - `set(next)` changes it on screen; `set(next, true)` also saves (debounced).
 * - Server changes (another tab or UI) are taken over unless local edits are still unsaved.
 * - Saves go one at a time; a failed one stays as a draft (also across a
 *   reload) and is offered again, never dropped or replaced silently (BS-60).
 */
export function useHomeLayout() {
  const [local] = useState(readLocal);
  const pref = usePref<HomeLayout>(LAYOUT_KEY, local);
  const save = useSavePref<HomeLayout>(LAYOUT_KEY, true);
  const qc = useQueryClient();
  const [items, setItems] = useState<LayoutItem[] | null>(null);
  const [saveState, setSaveState] = useState<LayoutSaveState>("saved");

  const latest = useRef<LayoutItem[] | null>(null);
  const confirmed = useRef<LayoutItem[] | null>(null); // what the server has, as far as we know
  const dirty = useRef(false); // local changes the server has not confirmed yet
  const timer = useRef<number | undefined>(undefined); // a save waiting for its debounce
  const inFlight = useRef(false);
  // The value our last save put into the query cache at once (optimistic): seeing it there says nothing about the server.
  const echo = useRef<string | null>(null);
  const failures = useRef(0);
  const retryTimer = useRef<number | undefined>(undefined);
  const stateRef = useRef<LayoutSaveState>("saved");
  const [draft] = useState(readDraft); // left unconfirmed by an earlier visit

  const setState = useCallback((st: LayoutSaveState) => {
    stateRef.current = st;
    setSaveState(st);
  }, []);

  const show = useCallback((next: LayoutItem[]) => {
    if (!latest.current || !same(latest.current, next)) {
      latest.current = next;
      setItems(next);
    }
  }, []);

  const flush = useCallback(() => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
    window.clearTimeout(retryTimer.current);
    retryTimer.current = undefined;
    const value = latest.current;
    if (!value) return;
    if (inFlight.current) return; // sent again when the one in flight is answered
    inFlight.current = true;
    const body: HomeLayout = { version: VERSION, items: value };
    echo.current = JSON.stringify(body);
    save.mutate(
      body,
      {
        onSettled: (_d, err) => {
          inFlight.current = false;
          if (err) {
            const wait = RETRY_MS[Math.min(failures.current, RETRY_MS.length - 1)];
            failures.current++;
            if (stateRef.current !== "conflict") {
              setState("failed");
              retryTimer.current = window.setTimeout(() => flushRef.current(), wait);
            }
            return;
          }
          failures.current = 0;
          confirmed.current = value;
          if (stateRef.current !== "saved") setState("saved");
          if (latest.current === value && timer.current === undefined) {
            dirty.current = false;
            writeDraft(null);
          } else if (timer.current === undefined && dirty.current) {
            flushRef.current(); // changed while this one was on its way
          }
        },
      },
    );
  }, [save, setState]);
  const flushRef = useRef(flush);
  flushRef.current = flush;

  // Take over what the server (or the local copy, while it loads) has.
  const remote = pref.data;
  useEffect(() => {
    if (remote === undefined) return;
    if (echo.current !== null && JSON.stringify(remote) === echo.current) return; // our own optimistic copy
    echo.current = null;
    const old = remote !== null && remote.version !== VERSION;
    const next = remote === null || !(remote.version >= 2) ? defaultItems() : normalize(remote.items);
    // A draft left from last time wins over the local copy and waits for the server's answer.
    if (draft && !confirmed.current && !dirty.current) {
      dirty.current = true;
      show(draft.items);
    }
    if (pref.isPlaceholderData) {
      if (!dirty.current) show(next); // the local copy, for the first paint
      return;
    }
    if (dirty.current) {
      if (same(next, latest.current)) {
        // The server has what is on screen (e.g. the page-close save got through).
        confirmed.current = next;
        if (!inFlight.current && timer.current === undefined) {
          dirty.current = false;
          writeDraft(null);
          if (stateRef.current !== "saved") setState("saved");
        }
        return;
      }
      if (inFlight.current) return;
      const d = draft;
      if (d && !confirmed.current) {
        // First answer after a reload with an unconfirmed draft: send it again
        // if the server still has what it was made from, else ask.
        confirmed.current = next;
        if (d.base === null || same(d.base, next)) flushRef.current();
        else setState("conflict");
        return;
      }
      // Changed elsewhere while ours is unsaved: harmless while ours is about
      // to be sent (it is newer), a choice once ours has failed.
      if (stateRef.current !== "saved") {
        confirmed.current = next;
        window.clearTimeout(retryTimer.current);
        setState("conflict");
      }
      return;
    }
    confirmed.current = next;
    show(next);
    if (old) setRef.current?.(next, true); // store the upgrade once
  }, [remote]);

  // Server unreachable and nothing cached: start from the defaults rather than an empty page.
  useEffect(() => {
    if (pref.isError && !latest.current) {
      latest.current = defaultItems();
      setItems(latest.current);
    }
  }, [pref.isError]);

  const set = useCallback(
    (next: LayoutItem[], persist = false) => {
      latest.current = next;
      // Back to what the server has (a cancelled drag): nothing to save, server changes welcome again.
      dirty.current = persist || timer.current !== undefined || inFlight.current || stateRef.current !== "saved" || !same(next, confirmed.current);
      setItems(next);
      if (persist) {
        try {
          localStorage.setItem(LOCAL_KEY, JSON.stringify({ version: VERSION, items: next }));
        } catch {
          /* storage full or disabled: the server copy is what counts */
        }
        writeDraft({ items: next, base: confirmed.current });
        if (stateRef.current === "conflict") setState("failed"); // a new edit here: this layout is the one wanted
        window.clearTimeout(timer.current);
        timer.current = window.setTimeout(flush, 300);
      }
    },
    [flush, setState],
  );

  // The connection is back: try a failed save at once.
  useEffect(() => {
    const onOnline = () => {
      if (stateRef.current === "failed") flushRef.current();
    };
    window.addEventListener("online", onOnline);
    return () => window.removeEventListener("online", onOnline);
  }, []);

  // Leaving the page with a save still waiting: send it anyway. Nobody hears
  // the answer, so the draft stays in localStorage until a later visit sees
  // the server has it.
  useEffect(() => {
    const onHide = () => {
      if (timer.current === undefined || !latest.current) return;
      window.clearTimeout(timer.current);
      timer.current = undefined;
      void api.PUT("/prefs/{key}", {
        params: { path: { key: LAYOUT_KEY } },
        body: { value: { version: VERSION, items: latest.current } },
        keepalive: true,
      });
    };
    window.addEventListener("pagehide", onHide);
    return () => {
      window.removeEventListener("pagehide", onHide);
      window.clearTimeout(retryTimer.current);
      onHide(); // navigating away inside the app
    };
  }, []);

  const setRef = useRef(set);
  setRef.current = set;

  const reset = useCallback(() => set(defaultItems(), true), [set]);

  /** Save what is on screen now (after a failure, or over a change made elsewhere). */
  const retry = useCallback(() => {
    if (stateRef.current === "conflict") setState("failed");
    failures.current = 0;
    flushRef.current();
  }, [setState]);

  /** Drop the unsaved edit and show what the server has. */
  const discard = useCallback(() => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
    window.clearTimeout(retryTimer.current);
    failures.current = 0;
    dirty.current = false;
    writeDraft(null);
    setState("saved");
    if (confirmed.current) show(confirmed.current);
    void qc.invalidateQueries({ queryKey: keys.pref(LAYOUT_KEY) });
  }, [qc, setState, show]);

  return useMemo(
    () => ({ items, set, reset, saveState, retry, discard }),
    [items, set, reset, saveState, retry, discard],
  );
}

export type HomeLayoutApi = ReturnType<typeof useHomeLayout>;
