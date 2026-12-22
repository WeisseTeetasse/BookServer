// The address that opens a passage of the search inside books in the web
// reader: /read/:bookId?q=…&file=…&match=… (the reader asks the server where
// that is, GET /reader/{bookId}/find).
import type { TextSnippet } from "../api/search";

/** A hit: the text searched for, the chapter file and which match there (from 0). */
export interface Passage {
  q: string;
  file: string;
  match: number;
}

/** Null for a passage the reader cannot open (the book has no KEPUB). `q`: the search that found it. */
export function passageHref(bookId: number, q: string, s: TextSnippet): string | null {
  if (!s.file) return null;
  return `/read/${bookId}?${new URLSearchParams({ q, file: s.file, match: String(s.match ?? 0) })}`;
}

/** The passage an address asks for, if it does. */
export function passageOf(params: URLSearchParams): Passage | null {
  const q = params.get("q") ?? "";
  const file = params.get("file") ?? "";
  if (!q.trim() || !file) return null;
  const match = Number(params.get("match") ?? 0);
  return { q, file, match: Number.isInteger(match) && match >= 0 ? match : 0 };
}
