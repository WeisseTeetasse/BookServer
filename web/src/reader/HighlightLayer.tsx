// Highlights and notes: in the text, the selection bar and their panel.
//
// Both bars sit in the page-number strip at the bottom, so they cover no
// text, and iOS has its own menu above a selection. While one is up, the
// window leaves taps and Escape to it (.hl-bar).
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useDeleteInReader, useReaderHighlights, useSetWebNote, sendUnsent, type ReaderHighlight } from "../api/readerHighlights";
import { reason } from "../api/queryClient";
import { copyText } from "../components/clipboard";
import { Icon } from "../library/icons";
import { useConnection } from "../state/connection";
import { useReader } from "./context";
import "./highlights.css";
import { NoteEditor } from "./NoteEditor";
import { Panel } from "./Panel";
import type { Mark, TextRange } from "./types";
import { newHighlightId, rangeKey, unsent, useUnsent, type Unsent } from "./unsent";

/** How often waiting highlights are tried again. */
export const RESEND_MS = 10_000;

/** One highlight as this window shows it: saved, or still waiting. */
interface Item {
  key: string;
  text: string;
  note: string | null;
  range: TextRange | null;
  source: "kobo" | "web";
  chapter: string | null;
  saved?: ReaderHighlight;
  waiting?: Unsent;
}

type Selection = TextRange & { text: string };

const sameWords = (h: ReaderHighlight, u: Unsent) => h.source === "web" && h.text === u.text && rangeKey(h.range) === rangeKey(u.range);

/** The saved highlights and, after them, the ones still on their way. */
function merge(saved: ReaderHighlight[], waiting: Unsent[]): Item[] {
  // One on its way may be in the server's list already: show it once, and
  // not at all when it was deleted meanwhile.
  const shown = saved.filter((h) => !waiting.some((u) => sameWords(h, u)));
  return [
    ...shown.map((h): Item => ({
      key: String(h.id), text: h.text, note: h.note, range: h.range, source: h.source, chapter: h.chapterTitle, saved: h,
    })),
    ...waiting.filter((u) => !u.deleted).map((u): Item => ({
      key: `new:${u.id}`, text: u.text, note: u.note, range: u.range, source: "web", chapter: null, waiting: u,
    })),
  ];
}

export function HighlightLayer() {
  const reader = useReader();
  const { engine, bookId, panel } = reader;
  const qc = useQueryClient();
  const list = useReaderHighlights(bookId, engine !== null);
  const allWaiting = useUnsent((s) => s.list);
  const items = useMemo(
    () => merge(list.data ?? [], allWaiting.filter((u) => u.bookId === bookId)),
    [list.data, allWaiting, bookId],
  );

  const [selection, setSelection] = useState<Selection | null>(null);
  /** The highlight that was tapped. */
  const [open, setOpen] = useState<string | null>(null);
  /** What the note window is for: a new highlight, or one there is. */
  const [editing, setEditing] = useState<{ selection: Selection } | { key: string } | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const setNote = useSetWebNote(bookId);
  const del = useDeleteInReader(bookId);

  // ---- the marks in the text ----

  const marks = useMemo<Mark[]>(
    () => items.flatMap((i) => (i.range ? [{ id: `hl:${i.key}`, range: i.range, style: i.note ? "note" : "highlight" } as const] : [])),
    [items],
  );
  const setMarks = useRef(reader.setMarks);
  setMarks.current = reader.setMarks;
  const markList = JSON.stringify(marks);
  useEffect(() => setMarks.current("highlights", marks), [engine, markList]); // eslint-disable-line react-hooks/exhaustive-deps

  // ---- what happens on the page ----

  const dismiss = useCallback(() => {
    setOpen(null);
    if (engine?.selection()) engine.clearSelection();
    setSelection(null);
  }, [engine]);

  useEffect(() => {
    if (!engine) return;
    const read = () => engine.selection();
    const off = [
      engine.on("select", () => {
        const s = read();
        setSelection(s);
        if (s) setOpen(null);
      }),
      engine.on("mark", ({ id }) => id.startsWith("hl:") && setOpen(id.slice(3))),
      engine.on("tap", () => setOpen(null)),
      engine.on("page", ({ cause }) => {
        setOpen(null);
        // Another page leaves the selected words behind; a new layout keeps them.
        if (cause !== "layout" && read()) engine.clearSelection();
        setSelection(read());
      }),
      engine.on("key", (e) => e.key === "Escape" && dismiss()),
    ];
    return () => off.forEach((f) => f());
  }, [engine, dismiss]);

  // ---- sending what waits ----

  // Not while a note is written on one that waits: once it is through it has
  // another key, and the window would close on the typed words. Closing the
  // window sends.
  const editingItem = editing && "key" in editing ? items.find((i) => i.key === editing.key) : undefined;
  const noting = !!editingItem?.waiting;
  const send = useCallback(() => void (noting || sendUnsent(qc)), [qc, noting]);
  const link = useConnection((s) => s.link);
  useEffect(() => {
    if (link === "live") send();
  }, [link, send]);
  const anyWaiting = allWaiting.length > 0;
  useEffect(() => {
    send();
    const seen = () => document.visibilityState === "visible" && send();
    window.addEventListener("online", send);
    document.addEventListener("visibilitychange", seen);
    return () => {
      window.removeEventListener("online", send);
      document.removeEventListener("visibilitychange", seen);
    };
  }, [send]);
  useEffect(() => {
    if (!anyWaiting) return;
    const t = window.setInterval(send, RESEND_MS);
    return () => window.clearInterval(t);
  }, [anyWaiting, send]);

  // ---- what the owner does ----

  const done = () => {
    engine?.clearSelection();
    setSelection(null);
  };

  const add = (s: Selection, note: string | null) => {
    const { text, ...range } = s;
    unsent.add({ bookId, id: newHighlightId(), range, text, note });
    done();
    send();
  };

  const copy = (text: string) => {
    void copyText(text).then((ok) => setNotice(ok ? "Copied" : "Could not copy"));
  };

  useEffect(() => {
    if (!notice) return;
    const t = window.setTimeout(() => setNotice(null), 2000);
    return () => window.clearTimeout(t);
  }, [notice]);

  const current = open === null ? undefined : items.find((i) => i.key === open);
  // Sent while its bar was open: it goes on under its new name.
  const sent = useRef<Item | undefined>(undefined);
  useEffect(() => {
    if (current) sent.current = current;
    else if (open?.startsWith("new:") && sent.current?.key === open) {
      const was = sent.current;
      const now = items.find((i) => i.saved && i.text === was.text && rangeKey(i.range) === rangeKey(was.range));
      setOpen(now?.key ?? null);
    }
  }, [current, items, open]);

  const erase = (i: Item) => {
    setOpen(null);
    if (i.waiting) {
      unsent.patch(i.waiting.id, { deleted: true, refused: undefined });
      send();
    } else del.mutate(i.saved!.id);
  };

  const closeEditor = () => {
    setEditing(null);
    setNote.reset();
    done();
  };
  const saveNote = (note: string | null) => {
    if (!editing) return;
    if ("selection" in editing) {
      add(editing.selection, note);
      setEditing(null);
    } else if (editingItem?.waiting) {
      unsent.patch(editingItem.waiting.id, { note });
      send();
      closeEditor();
    } else if (editingItem?.saved) {
      setNote.mutate({ id: editingItem.saved.id, note }, { onSuccess: closeEditor });
    } else closeEditor(); // it was deleted meanwhile
  };

  const bar = editing ? null : selection ? "selection" : current ? "mark" : null;

  // A click or Escape in the window around the page puts the bar away too.
  // (On the page itself the engine tells.)
  useEffect(() => {
    if (!bar) return;
    const clicked = (e: MouseEvent) => {
      if (!(e.target as Element).closest?.(".hl-bar, .hl-notice, .reader-shade")) dismiss();
    };
    const pressed = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault(); // the window leaves it alone
      dismiss();
    };
    document.addEventListener("click", clicked);
    window.addEventListener("keydown", pressed, true);
    return () => {
      document.removeEventListener("click", clicked);
      window.removeEventListener("keydown", pressed, true);
    };
  }, [bar, dismiss]);

  return (
    <>
      {bar === "selection" && (
        // Keeps the selection while a button is pressed.
        <div className="hl-bar" role="toolbar" aria-label="Selected text" onPointerDown={(e) => e.preventDefault()}>
          <div className="hl-bar-row">
            <button type="button" className="hl-ib" onClick={() => add(selection!, null)}>
              <span className="hl-swatch" />
              Highlight
            </button>
            <button type="button" className="hl-ib" onClick={() => setEditing({ selection: selection! })}>
              <NoteIcon />
              Note
            </button>
            <button
              type="button"
              className="hl-ib"
              onClick={() => {
                copy(selection!.text);
                done();
              }}
            >
              <CopyIcon />
              Copy
            </button>
          </div>
        </div>
      )}
      {bar === "mark" && current && (
        <div className="hl-bar" role="toolbar" aria-label="Highlight">
          {current.note && <p className="hl-bar-note">{current.note}</p>}
          {current.waiting && <p className="hl-bar-hint">{waitingText(current.waiting)}</p>}
          {current.source === "kobo" && <p className="hl-bar-hint">Made on the Kobo. Deleting it here leaves it there.</p>}
          <div className="hl-bar-row">
            {current.source === "web" && (
              <button type="button" className="hl-ib" onClick={() => setEditing({ key: current.key })}>
                <NoteIcon />
                {current.note ? "Edit note" : "Add note"}
              </button>
            )}
            <button type="button" className="hl-ib" onClick={() => copy(current.text)}>
              <CopyIcon />
              Copy
            </button>
            <button type="button" className="hl-ib" onClick={() => erase(current)}>
              <Icon name="trash" size={18} />
              Delete
            </button>
            <button type="button" className="hl-ib" aria-label="Close" onClick={() => setOpen(null)}>
              <Icon name="x" size={18} />
            </button>
          </div>
        </div>
      )}
      {(notice || del.isError) && !editing && (
        <p className={`hl-notice ${bar ? "above" : ""}`} role="status">
          {del.isError ? `The highlight was not deleted: ${reason(del.error)}` : notice}
          {del.isError && (
            <button type="button" className="reader-go" onClick={() => del.reset()}>
              OK
            </button>
          )}
        </p>
      )}
      {panel === "highlights" && (
        <Panel side="right" title="Highlights">
          <div className="reader-pb">
            {list.isError && !list.data && (
              <p className="reader-hl-empty" role="alert">
                The highlights could not be loaded: {reason(list.error)}.{" "}
                <button type="button" className="reader-go" onClick={() => void list.refetch()}>
                  Try again
                </button>
              </p>
            )}
            {items.length === 0 && list.data && <p className="reader-hl-empty">No highlights in this book yet. Select text to make one.</p>}
            {items.map((i) => (
              <div key={i.key} className="reader-hl-item">
                <button type="button" className="reader-hl-hit" disabled={!i.range} onClick={() => reader.lookUp({ kind: "range", range: i.range! })}>
                  <small>{[i.chapter, i.source === "kobo" ? "Kobo" : "Web reader", !i.range && "not found in the text"].filter(Boolean).join(" · ")}</small>
                  {i.text}
                  {i.note && <i>{i.note}</i>}
                </button>
                {i.waiting && (
                  <p className="reader-hl-waiting">
                    <span>{waitingText(i.waiting)}</span>
                    {i.waiting.refused && (
                      <button type="button" className="reader-go" onClick={() => erase(i)}>
                        Delete
                      </button>
                    )}
                  </p>
                )}
              </div>
            ))}
          </div>
        </Panel>
      )}
      {editing && ("selection" in editing || editingItem) && (
        <NoteEditor
          quote={"selection" in editing ? editing.selection.text : editingItem!.text}
          note={"selection" in editing ? "" : (editingItem!.note ?? "")}
          saving={setNote.isPending}
          error={setNote.isError ? `The note was not saved: ${reason(setNote.error)}.` : null}
          onSave={saveNote}
          onClose={closeEditor}
        />
      )}
    </>
  );
}

const waitingText = (u: Unsent) => (u.refused ? `Not saved: ${u.refused}` : "Not on the server yet");

const NoteIcon = () => (
  <svg className="hl-icon" viewBox="0 0 24 24" aria-hidden="true">
    <path d="M5 4h14v11l-5 5H5zM14 20v-5h5M8.5 9h7M8.5 12.5h4" />
  </svg>
);

const CopyIcon = () => (
  <svg className="hl-icon" viewBox="0 0 24 24" aria-hidden="true">
    <rect x="8" y="8" width="12" height="12" rx="2" />
    <path d="M16 8V5a1 1 0 0 0-1-1H5a1 1 0 0 0-1 1v10a1 1 0 0 0 1 1h3" />
  </svg>
);
