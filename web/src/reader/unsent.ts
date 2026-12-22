// Highlights made in the reader that the server has not confirmed yet. They
// are kept in localStorage, so they survive a signal gap and a closed window.
// Every change reads the list fresh first: another reader window may have
// changed it.
import { create } from "zustand";
import type { TextRange } from "./types";

export interface Unsent {
  bookId: number;
  /** The client's id: the server creates one highlight however often it gets it. */
  id: string;
  range: TextRange;
  text: string;
  note: string | null;
  /** Deleted before it was confirmed: the server may have it, so it is still sent, then deleted. */
  deleted?: boolean;
  /** Why the server refused it; it stays until it gets through or is deleted. */
  refused?: string;
}

/** The same stretch of text gives the same string, however its keys are ordered. */
export const rangeKey = (r: TextRange | null) =>
  r ? `${r.file}|${r.start.span}:${r.start.char}|${r.end.span}:${r.end.char}` : "";

export const UNSENT_KEY = "bookserver.reader.unsentHighlights";

/** Only used while localStorage takes nothing (full, or blocked). */
let memory: Unsent[] | null = null;

function read(): Unsent[] {
  if (memory) return memory;
  try {
    const list: unknown = JSON.parse(localStorage.getItem(UNSENT_KEY) ?? "[]");
    return Array.isArray(list) ? (list as Unsent[]).filter((u) => u && u.id && u.range && u.bookId) : [];
  } catch {
    return [];
  }
}

function write(list: Unsent[]) {
  try {
    if (list.length) localStorage.setItem(UNSENT_KEY, JSON.stringify(list));
    else localStorage.removeItem(UNSENT_KEY);
    memory = null;
  } catch {
    memory = list;
  }
}

export const useUnsent = create<{ list: Unsent[] }>(() => ({ list: read() }));

function change(fn: (list: Unsent[]) => Unsent[]) {
  const next = fn(read());
  write(next);
  useUnsent.setState({ list: next });
}

export const unsent = {
  list: read,
  get: (id: string) => read().find((u) => u.id === id),
  add: (u: Unsent) => change((l) => [...l, u]),
  patch: (id: string, p: Partial<Unsent>) => change((l) => l.map((u) => (u.id === id ? { ...u, ...p } : u))),
  remove: (id: string) => change((l) => l.filter((u) => u.id !== id)),
  /** Takes over what another window wrote. */
  reload: () => useUnsent.setState({ list: read() }),
  /** For tests. */
  reset: () => {
    memory = null;
    useUnsent.setState({ list: read() });
  },
};

if (typeof window !== "undefined") {
  window.addEventListener("storage", (e) => (e.key === UNSENT_KEY || e.key === null) && unsent.reload());
}

/**
 * A new highlight's id (a UUID). The browser's ready-made maker of these is
 * missing over plain http; getRandomValues is not.
 */
export function newHighlightId(): string {
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const hex = Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
