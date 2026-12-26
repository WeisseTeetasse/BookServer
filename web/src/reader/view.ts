// What the parts of this window (bars, contents, settings) share beyond the
// Reader of context.ts, which is for all parts.
import { createContext, useContext } from "react";
import type { components } from "../api/schema";
import type { Settings } from "./settings";
import type { PageInfo } from "./types";

export type ReaderBook = components["schemas"]["ReaderBook"];
export type Entry = ReaderBook["contents"][number];

export interface View {
  book: ReaderBook;
  /** Null until the first page is up. */
  page: PageInfo | null;
  /** The window's width, for two pages and the phone's sheets. */
  width: number;
  /** Pages side by side: 2 when the window has room for them at this text size. */
  columns: 1 | 2;
  settings: Settings;
  change(c: Partial<Settings>): void;
  barsShown: boolean;
  /** The contents entry of the page on screen. */
  current: number;
  /** Book percent of the page on screen. */
  percent: number | null;
  /** Minutes to the end of the chapter. */
  minutes: number;
  close(): void;
  /** Fullscreen like a video, where the browser can (not Safari on the iPhone). */
  fullscreen: { can: boolean; on: boolean; toggle(): void };
  /** Jumps to a share of the book (0 to 1), as a lookup. */
  seek(at: number): void;
  /** Where the lookup started, as a share of the book. */
  home: number | null;
}

export const ViewContext = createContext<View | null>(null);

export function useView(): View {
  const view = useContext(ViewContext);
  if (!view) throw new Error("useView outside the reader window");
  return view;
}

/**
 * The contents entry of the page on screen: the last one that starts on it or
 * before. -1 when the book has none that early. `anchorPage` says on which
 * screen of the chapter shown an anchor is.
 */
export function currentEntry(book: ReaderBook, file: string, page: number, anchorPage: (id: string) => number | null): number {
  const order = new Map(book.chapters.map((c, i) => [c.file, i]));
  const at = order.get(file);
  if (at === undefined) return -1;
  let current = -1;
  book.contents.forEach((e, i) => {
    const chapter = e.file === null ? undefined : order.get(e.file);
    if (chapter === undefined || chapter > at) return;
    // Of the entries in this chapter, the first counts from its start.
    if (chapter === at && e.id && current >= 0 && (anchorPage(e.id) ?? 1) > page) return;
    current = i;
  });
  return current;
}
