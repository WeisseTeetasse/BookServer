// How the reader looks on this device: page colour, text and window. Kept in
// localStorage, because a phone needs other sizes than the Mac.
import { useCallback, useState } from "react";
import { geometry } from "./engine/look";
import type { Look } from "./types";

export type Paper = "light" | "sepia" | "dark";
export type Margin = Look["margin"];
export type WindowStyle = "book" | "full";

export interface Settings {
  paper: Paper;
  size: number;
  /** A key of FONTS. */
  font: string;
  margin: Margin;
  lineHeight: number;
  window: WindowStyle;
}

/**
 * Two pages only when each of them still gets lines at least this long, in em
 * of the text size (about 45 letters); otherwise one page. So a smaller window,
 * larger text or wider margins turn the open book into a single page.
 */
export const TWO_PAGES_EM = 22;
/** What the open book's desk takes from the window's width (reader.css: inset 26px 34px). */
export const DESK = 68;
/** At and below this width panels come up from the bottom. */
export const PHONE = 700;
export const SIZE = { min: 14, max: 30 };
export const LINE_HEIGHTS = [1.45, 1.6, 1.8];

/** null: the book's own font (Iowan Old Style where it brings none). */
export const FONTS: Record<string, string | null> = {
  book: null,
  iowan: '"Iowan Old Style"',
  charter: "Charter",
  georgia: "Georgia",
  sans: "-apple-system",
};

/** The colours of the three kinds of paper, as the mockup has them. */
export const THEMES: Record<Paper, Record<string, string>> = {
  light: {
    page: "#fffdf9", desk: "#e9e1d1", ink: "#2b2a26", ink2: "#5d594f", ink3: "#8c8679", line: "#e6dfd0",
    glass: "#fffdf8f5", soft: "#f3eddf", accent: "#2f4a3a", on: "#f6f1e7", mark: "#ffe28a", hit: "#bfe0c9",
    sel: "#cfe0d5", fold: "#3c2d1a", panel: "#fffdf9",
  },
  sepia: {
    page: "#f6ead3", desk: "#e2d1b0", ink: "#46351f", ink2: "#6e5a3e", ink3: "#947f5e", line: "#e0cda8",
    glass: "#fbf2e0f5", soft: "#eddcb9", accent: "#5b4220", on: "#fbf3e2", mark: "#f7ce6b", hit: "#c9d8a8",
    sel: "#e2cf9f", fold: "#3c2d1a", panel: "#efe3ca",
  },
  dark: {
    page: "#1f1e1b", desk: "#141311", ink: "#cdc6b8", ink2: "#a29b8c", ink3: "#8a8375", line: "#35322c",
    glass: "#2a2824f7", soft: "#34312b", accent: "#a9c8b4", on: "#1b1f1c", mark: "#655218", hit: "#2f5a40",
    sel: "#3d5145", fold: "#000000", panel: "#262521",
  },
};

const KEY = "bookserver.reader.look";

export function defaults(width: number): Settings {
  return { paper: "light", size: width < PHONE ? 18 : 19, font: "book", margin: "normal", lineHeight: 1.6, window: "book" };
}

/** What is stored, with anything odd replaced by the default. */
export function readSettings(stored: string | null, width: number): Settings {
  const d = defaults(width);
  let s: Partial<Settings> = {};
  try {
    s = JSON.parse(stored ?? "{}") as Partial<Settings>;
  } catch {
    return d;
  }
  return {
    paper: s.paper && s.paper in THEMES ? s.paper : d.paper,
    size: typeof s.size === "number" && s.size >= SIZE.min && s.size <= SIZE.max ? Math.round(s.size) : d.size,
    font: s.font && s.font in FONTS ? s.font : d.font,
    margin: s.margin === "narrow" || s.margin === "wide" || s.margin === "normal" ? s.margin : d.margin,
    lineHeight: LINE_HEIGHTS.includes(s.lineHeight!) ? s.lineHeight! : d.lineHeight,
    window: s.window === "full" || s.window === "book" ? s.window : d.window,
  };
}

function load(width: number): Settings {
  try {
    return readSettings(localStorage.getItem(KEY), width);
  } catch {
    return defaults(width);
  }
}

export function useSettings(): [Settings, (change: Partial<Settings>) => void] {
  const [settings, set] = useState(() => load(window.innerWidth));
  const change = useCallback((c: Partial<Settings>) => {
    set((old) => {
      const next = { ...old, ...c };
      try {
        localStorage.setItem(KEY, JSON.stringify(next));
      } catch {
        // Private browsing: it lasts as long as the window.
      }
      return next;
    });
  }, []);
  return [settings, change];
}

/** One page or two, for a window this wide. The same for both window styles, so that choosing one does not take the choice away. */
export function columnsFor(s: Pick<Settings, "size" | "margin">, width: number): 1 | 2 {
  const g = geometry(Math.max(1, width - DESK), 1, { columns: 2, margin: s.margin, size: s.size });
  return g.column >= TWO_PAGES_EM * s.size ? 2 : 1;
}

export function lookOf(s: Settings, width: number): Look {
  const t = THEMES[s.paper];
  return {
    font: FONTS[s.font] ?? null,
    size: s.size,
    lineHeight: s.lineHeight,
    margin: s.margin,
    columns: columnsFor(s, width),
    colors: { page: t.page, ink: t.ink, accent: t.accent, highlight: t.mark, hit: t.hit, selection: t.sel },
  };
}
