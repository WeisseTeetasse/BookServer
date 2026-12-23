// Search in this book, and opening a hit of the app's search (?q=&file=&match=
// in the address). The hits come from the same search and index as the global
// one and the book page's, narrowed to this book.
import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { api, ApiError, unwrap } from "../api/client";
import { keys } from "../api/keys";
import { useBookTextSearch, type TextSnippet } from "../api/search";
import type { components } from "../api/schema";
import { passageOf, type Passage } from "../search/passage";
import { useReader } from "./context";
import { ReaderIcon } from "./icons";
import { Panel } from "./Panel";
import "./searchpanel.css";

/** Which hit of the list is meant. */
type Hit = Omit<Passage, "q">;

/** The list's entry for a hit: its own, else the last one of its chapter that starts before it. */
export function entryOf(items: TextSnippet[], hit: Hit): number {
  let found = -1;
  items.forEach((s, i) => {
    if (s.file !== hit.file) return;
    if (found < 0 || (s.match ?? 0) <= hit.match) found = i;
  });
  return found;
}

export function SearchPanel() {
  const reader = useReader();
  const { bookId, panel, openPanel } = reader;
  // A jump ends after an await: it must reach the reader as it is then.
  const latest = useRef(reader);
  latest.current = reader;
  const qc = useQueryClient();
  const [params, setParams] = useSearchParams();

  const [typed, setTyped] = useState("");
  const [q, setQ] = useState("");
  const [hit, setHit] = useState<Hit | null>(null);
  const [note, setNote] = useState<string | null>(null);
  useEffect(() => {
    const t = setTimeout(() => setQ(typed.trim()), 200);
    return () => clearTimeout(t);
  }, [typed]);
  const { data, isError, refetch } = useBookTextSearch(bookId, q);
  const shown = q ? data : undefined;
  const items = shown?.items.filter((s) => s.file) ?? [];

  const asked = useRef(0);
  const jump = useCallback(
    async (p: Passage) => {
      const n = ++asked.current;
      setHit({ file: p.file, match: p.match });
      setNote(null);
      const fail = (text: string) => {
        setNote(text);
        latest.current.openPanel("search");
      };
      try {
        const range = unwrap(await api.GET("/reader/{bookId}/find", { params: { path: { bookId }, query: p } }));
        if (n !== asked.current) return; // another hit was asked for meanwhile
        latest.current.lookUp({ kind: "range", range });
        latest.current.setMarks("search", [{ id: "search-hit", range, style: "hit" }]);
      } catch (e) {
        if (n !== asked.current) return;
        if (!(e instanceof ApiError) || e.status !== 404) return fail("The server did not answer. Try the hit again.");
        // Not there word for word (a chapter the Kobo format does not number,
        // or the file was replaced): the chapter is the best there is.
        const book = qc.getQueryData<components["schemas"]["ReaderBook"]>(keys.readerBook(bookId));
        if (!book?.chapters.some((c) => c.file === p.file)) return fail("The book has changed since this search.");
        latest.current.setMarks("search", []);
        latest.current.lookUp({ kind: "href", file: p.file });
        fail("These words could not be marked. This is their chapter.");
      }
    },
    [bookId, qc],
  );

  // A hit of the app's search, asked for in the address: once, and then taken
  // out of it, so that a reload opens at the place again.
  const arrived = useRef(false);
  useEffect(() => {
    if (arrived.current) return;
    arrived.current = true;
    const p = passageOf(params);
    if (!p) return;
    setTyped(p.q);
    setQ(p.q.trim());
    setParams(
      (old) => {
        const next = new URLSearchParams(old);
        for (const k of ["q", "file", "match"]) next.delete(k);
        return next;
      },
      { replace: true },
    );
    void jump(p);
  }, [params, setParams, jump]);

  const at = hit ? entryOf(items, hit) : -1;
  const open = (s: TextSnippet) => void jump({ q: shown!.query, file: s.file!, match: s.match ?? 0 });
  /** On to the next hit (or back), round the ends. */
  const step = (by: 1 | -1) => {
    if (!items.length) return;
    const next = at < 0 ? (by > 0 ? 0 : items.length - 1) : (at + by + items.length) % items.length;
    open(items[next]);
  };

  // Enter before the answer for the typed words is there: its first hit opens when it is.
  const [wanted, setWanted] = useState<string | null>(null);
  useEffect(() => {
    if (wanted === null || shown?.query !== wanted) return;
    setWanted(null);
    if (items.length) open(items[0]);
  });

  const field = useRef<HTMLInputElement>(null);
  const current = useRef<HTMLButtonElement>(null);
  const isOpen = panel === "search";
  // Closed before the answer: nothing opens any more. (A hit that was clicked still does.)
  useEffect(() => {
    if (!isOpen) setWanted(null);
  }, [isOpen]);
  const empty = typed === "";
  useEffect(() => {
    // Not over a list of hits: on a phone the keyboard would cover it.
    if (isOpen && empty) field.current?.focus();
  }, [isOpen, empty]);
  useEffect(() => {
    if (isOpen) current.current?.scrollIntoView?.({ block: "nearest" });
  }, [isOpen, at]);

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing) return;
    if (e.key === "Escape") {
      e.preventDefault();
      openPanel(null);
      return;
    }
    if (e.key !== "Enter" && e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    e.preventDefault();
    const text = typed.trim();
    if (shown?.query !== text) {
      setQ(text);
      setWanted(text || null);
    } else step(e.key === "ArrowUp" || (e.key === "Enter" && e.shiftKey) ? -1 : 1);
  };

  if (!isOpen) return null;
  return (
    <Panel side="right" title="Search in this book">
      <label className="reader-fi">
        <ReaderIcon name="search" />
        <input
          ref={field}
          type="text"
          inputMode="search"
          enterKeyHint="search"
          value={typed}
          placeholder="A word or a phrase"
          aria-label="Search in this book"
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="off"
          spellCheck={false}
          onChange={(e) => {
            asked.current++; // a hit of the old words that is still looked up is no longer wanted
            setTyped(e.target.value);
            setHit(null);
            setNote(null);
            setWanted(null);
          }}
          onKeyDown={onKeyDown}
        />
      </label>
      <div className="reader-pb">
        {note && (
          <p className="reader-count" role="alert">
            {note}
          </p>
        )}
        {q && (
          <p className="reader-count" role="status">
            {isError ? (
              <>
                The search did not work.{" "}
                <button type="button" className="reader-again" onClick={() => void refetch()}>
                  Try again
                </button>
              </>
            ) : !shown ? (
              "Searching…"
            ) : !shown.indexed ? (
              "The text of this book is not searchable yet."
            ) : shown.matches === 0 ? (
              `Nothing found for “${shown.query}”.`
            ) : (
              `${shown.matches} ${shown.matches === 1 ? "place" : "places"}${shown.items.length < shown.matches ? `, the first ${shown.items.length} shown` : ""}`
            )}
          </p>
        )}
        {items.map((s, i) => (
          <button
            key={`${s.file}#${s.match}`}
            ref={i === at ? current : undefined}
            type="button"
            className="reader-hit"
            aria-current={i === at || undefined}
            onClick={() => open(s)}
          >
            {s.chapter && <small>{s.chapter}</small>}
            {s.parts.map((p, k) => (p.hit ? <mark key={k}>{p.text}</mark> : <span key={k}>{p.text}</span>))}
          </button>
        ))}
      </div>
    </Panel>
  );
}
