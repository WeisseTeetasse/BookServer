// Highlights in the web reader, against a stand-in page engine: the marks in
// the text, the selection bar, notes, deleting, the panel, and highlights that
// wait for signal.
import { QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { sendUnsent, type ReaderHighlight } from "../api/readerHighlights";
import { useConnection } from "../state/connection";
import { apiError, deferred, json, sent, serve, write, writes, type Answer, type Req } from "../test/http";
import { testQueryClient } from "../test/render";
import { ReaderContext, type Panel, type Reader } from "./context";
import { HighlightLayer, RESEND_MS } from "./HighlightLayer";
import type { Engine, EngineEvents, Mark, TextRange } from "./types";
import { newHighlightId, unsent, UNSENT_KEY, type Unsent } from "./unsent";

// ---- a stand-in for the page engine ----

function fakeEngine() {
  const listeners = new Map<string, Set<(e: never) => void>>();
  let selection: (TextRange & { text: string }) | null = null;
  const emit = <K extends keyof EngineEvents>(k: K, e: EngineEvents[K]) =>
    act(() => listeners.get(k)?.forEach((f) => f(e as never)));
  const engine = {
    on: (k: string, f: (e: never) => void) => {
      if (!listeners.has(k)) listeners.set(k, new Set());
      listeners.get(k)!.add(f);
      return () => void listeners.get(k)!.delete(f);
    },
    selection: () => selection,
    clearSelection: vi.fn(() => {
      selection = null;
    }),
  } as unknown as Engine & { clearSelection: ReturnType<typeof vi.fn> };
  return {
    engine,
    emit,
    select(s: (TextRange & { text: string }) | null) {
      selection = s;
      emit("select", undefined);
    },
    listening: () => [...listeners.values()].reduce((n, s) => n + s.size, 0),
  };
}

// Keys in the engine's order; the server sends them in its own.
const range = (from: number, to: number, file = "OEBPS/ch1.xhtml"): TextRange => ({
  file,
  start: { span: "kobo.1.1", char: from },
  end: { span: "kobo.2.1", char: to },
});
const asServer = (r: TextRange) => ({ end: { char: r.end.char, span: r.end.span }, file: r.file, start: { char: r.start.char, span: r.start.span } });

const WORDS = "Über den Wörtern 🌊 kam die Flut.";
const picked = { ...range(0, 12), text: WORDS };

const hl = (id: number, p: Partial<ReaderHighlight> = {}): ReaderHighlight => ({
  id,
  kind: p.note ? "note" : "highlight",
  source: "web",
  range: asServer(range(id, id + 5)),
  text: `Made-up line ${id}`,
  note: null,
  chapterTitle: "The Harbour",
  position: 0.1,
  createdAt: "2026-12-10T10:00:00Z",
  ...p,
});

const waiting = (p: Partial<Unsent> = {}): Unsent => ({
  bookId: 7,
  id: "11111111-2222-4333-8444-555555555555",
  range: range(0, 12),
  text: WORDS,
  note: null,
  ...p,
});

const list = "/api/reader/7/highlights";

/** A server holding `saved`, with POST/PATCH/DELETE that work. */
function server(saved: ReaderHighlight[] = [], over: (r: Req) => Answer | undefined = () => undefined) {
  const items = [...saved];
  const ids = new Map<string, ReaderHighlight>();
  let next = 100;
  serve((r) => {
    const own = over(r);
    if (own) return own;
    if (r.method === "GET") return json({ items });
    const body = r.body as { id: string; range: TextRange; text: string; note?: string | null };
    if (r.method === "POST") {
      const made = ids.get(body.id) ?? hl(next++, { range: asServer(body.range), text: body.text, note: body.note ?? null });
      if (!ids.has(body.id)) items.push(made);
      ids.set(body.id, made);
      return json(made);
    }
    const id = Number(r.path.split("/").pop());
    const i = items.findIndex((h) => h.id === id);
    if (i < 0) return apiError(404, "no such highlight");
    if (r.method === "DELETE") {
      items.splice(i, 1);
      return new Response(null, { status: 204 });
    }
    items[i] = { ...items[i], note: body.note ?? null, kind: body.note ? "note" : "highlight" };
    return json(items[i]);
  });
  return items;
}

function show(opts: { panel?: Panel | null; open?: boolean } = {}) {
  const fake = fakeEngine();
  const setMarks = vi.fn<Reader["setMarks"]>();
  const lookUp = vi.fn<Reader["lookUp"]>();
  const openPanel = vi.fn<Reader["openPanel"]>();
  const reader: Reader = { bookId: 7, engine: opts.open === false ? null : fake.engine, panel: opts.panel ?? null, openPanel, lookUp, setMarks };
  const qc = testQueryClient();
  const view = render(
    <QueryClientProvider client={qc}>
      <ReaderContext.Provider value={reader}>
        <HighlightLayer />
      </ReaderContext.Provider>
    </QueryClientProvider>,
  );
  /** The marks the page has now. */
  const marks = (): Mark[] => {
    expect(setMarks.mock.lastCall?.[0]).toBe("highlights");
    return setMarks.mock.lastCall![1];
  };
  return { ...view, ...fake, qc, setMarks, lookUp, openPanel, marks };
}

const button = (name: string) => screen.getByRole("button", { name });
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

beforeEach(() => unsent.reset());
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  useConnection.setState({ link: "connecting" });
});

describe("marks in the text", () => {
  it("marks every highlight that has a place, notes underlined", async () => {
    server([hl(1), hl(2, { note: "why" }), hl(3, { range: null, source: "kobo" })]);
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(2));
    expect(t.marks()).toEqual([
      { id: "hl:1", range: asServer(range(1, 6)), style: "highlight" },
      { id: "hl:2", range: asServer(range(2, 7)), style: "note" },
    ]);
  });

  it("marks one that still waits, once, though the server's list has it", async () => {
    unsent.add(waiting());
    // The server stored it, but its answer was lost.
    server([hl(5, { range: asServer(picked), text: WORDS })], (r) => (r.method === "POST" ? apiError(503) : undefined));
    const t = show({ panel: "highlights" });
    await screen.findByText("Not on the server yet");
    await waitFor(() => expect(sent("GET", list)).toHaveLength(1));
    expect(t.marks().map((m) => m.id)).toEqual([`hl:new:${waiting().id}`]);
    expect(screen.getAllByText(WORDS)).toHaveLength(1);
  });

  it("asks for nothing until the book is open", async () => {
    server([hl(1)]);
    show({ open: false, panel: "highlights" });
    await act(() => new Promise((done) => setTimeout(done, 20)));
    expect(sent("GET", list)).toEqual([]);
  });

  it("stops listening when it goes", async () => {
    server();
    const t = show();
    expect(t.listening()).toBeGreaterThan(0);
    t.unmount();
    expect(t.listening()).toBe(0);
  });
});

describe("the selection bar", () => {
  it("highlights the selected text", async () => {
    server();
    const t = show();
    expect(screen.queryByRole("toolbar")).toBeNull();
    t.select(picked);
    await userEvent.click(button("Highlight"));
    await waitFor(() => expect(unsent.list()).toEqual([]));
    const [post] = sent("POST", list);
    expect(post.body).toEqual({ id: expect.stringMatching(uuid), range: range(0, 12), text: WORDS, note: null });
    expect(writes()).toHaveLength(1);
    expect(t.engine.clearSelection).toHaveBeenCalled();
    expect(screen.queryByRole("toolbar")).toBeNull();
    await waitFor(() => expect(t.marks()).toEqual([{ id: "hl:100", range: asServer(range(0, 12)), style: "highlight" }]));
  });

  it("goes when the selection goes", () => {
    server();
    const t = show();
    t.select(picked);
    screen.getByRole("toolbar", { name: "Selected text" });
    t.select(null);
    expect(screen.queryByRole("toolbar")).toBeNull();
  });

  it("keeps the selection while a button is pressed", () => {
    server();
    const t = show();
    t.select(picked);
    // fireEvent is false when the default was prevented.
    expect(fireEvent.pointerDown(button("Highlight"))).toBe(false);
  });

  it("makes a highlight with a note", async () => {
    server();
    const t = show();
    t.select(picked);
    await userEvent.click(button("Note"));
    const dialog = screen.getByRole("dialog", { name: "Note" });
    expect(within(dialog).getByText(WORDS)).toBeInTheDocument();
    expect(screen.queryByRole("toolbar")).toBeNull();
    // Opening the window may take the selection away: the words are kept.
    t.select(null);
    await userEvent.type(screen.getByRole("textbox", { name: "Your note" }), "  Grüße 🌊  ");
    await userEvent.click(button("Save"));
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => expect(unsent.list()).toEqual([]));
    expect(writes()).toEqual([write("POST", list, { id: expect.stringMatching(uuid), range: range(0, 12), text: WORDS, note: "Grüße 🌊" })]);
    await waitFor(() => expect(t.marks()[0]?.style).toBe("note"));
  });

  it("makes nothing when the note window is cancelled", async () => {
    server();
    const t = show();
    t.select(picked);
    await userEvent.click(button("Note"));
    await userEvent.type(screen.getByRole("textbox"), "no{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(unsent.list()).toEqual([]);
    expect(writes()).toEqual([]);
  });

  it("keeps the typed words when tapped beside the window, and its keys from the reader", async () => {
    server();
    const t = show();
    const keys = vi.fn();
    window.addEventListener("keydown", keys);
    t.select(picked);
    await userEvent.click(button("Note"));
    await userEvent.type(screen.getByRole("textbox"), "a b{ArrowLeft}");
    expect(keys).not.toHaveBeenCalled();
    window.removeEventListener("keydown", keys);
    const shade = document.querySelector(".reader-shade")!;
    // The press is stopped, so the focus and the keys stay in the window.
    expect(fireEvent.mouseDown(shade)).toBe(false);
    fireEvent.click(shade);
    expect(screen.getByRole("textbox")).toHaveValue("a b");
  });

  it("copies the selected text over plain http", async () => {
    server();
    let copied = "";
    const exec = vi.fn(() => {
      copied = document.querySelector<HTMLTextAreaElement>("body > textarea")!.value;
      return true;
    });
    document.execCommand = exec;
    vi.stubGlobal("isSecureContext", false);
    const t = show();
    t.select(picked);
    await userEvent.click(button("Copy"));
    expect(exec).toHaveBeenCalledWith("copy");
    expect(copied).toBe(WORDS);
    expect(await screen.findByRole("status")).toHaveTextContent("Copied");
    expect(writes()).toEqual([]);
  });
});

describe("a tapped highlight", () => {
  it("shows the note and changes it", async () => {
    server([hl(1, { note: "first thought" })]);
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(1));
    t.emit("mark", { id: "hl:1" });
    const bar = screen.getByRole("toolbar", { name: "Highlight" });
    expect(within(bar).getByText("first thought")).toBeInTheDocument();
    await userEvent.click(button("Edit note"));
    const box = screen.getByRole("textbox", { name: "Your note" });
    expect(box).toHaveValue("first thought");
    await userEvent.clear(box);
    await userEvent.type(box, "second thought");
    await userEvent.click(button("Save"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(writes()).toEqual([write("PATCH", `${list}/1`, { note: "second thought" })]);
  });

  it("removes a note that is emptied", async () => {
    server([hl(1, { note: "gone soon" })]);
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(1));
    t.emit("mark", { id: "hl:1" });
    await userEvent.click(button("Edit note"));
    await userEvent.clear(screen.getByRole("textbox"));
    await userEvent.click(button("Save"));
    await waitFor(() => expect(t.marks()[0].style).toBe("highlight"));
    expect(writes()).toEqual([write("PATCH", `${list}/1`, { note: null })]);
  });

  it("keeps the typed note when saving fails", async () => {
    server([hl(1)], (r) => (r.method === "PATCH" ? apiError(500, "disk full") : undefined));
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(1));
    t.emit("mark", { id: "hl:1" });
    await userEvent.click(button("Add note"));
    await userEvent.type(screen.getByRole("textbox"), "do not lose me");
    await userEvent.click(button("Save"));
    expect(await screen.findByRole("alert")).toHaveTextContent("The note was not saved: disk full.");
    expect(screen.getByRole("textbox")).toHaveValue("do not lose me");
  });

  it("deletes it at once", async () => {
    const answer = deferred<Response>();
    server([hl(1)], (r) => (r.method === "DELETE" ? answer.promise : undefined));
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(1));
    t.emit("mark", { id: "hl:1" });
    expect(screen.queryByText(/leaves it there/)).toBeNull();
    await userEvent.click(button("Delete"));
    await waitFor(() => expect(t.marks()).toEqual([]));
    expect(screen.queryByRole("toolbar")).toBeNull();
    expect(writes()).toEqual([write("DELETE", "/api/highlights/1")]);
    await act(async () => answer.resolve(new Response(null, { status: 204 })));
  });

  it("brings it back and says so when deleting fails", async () => {
    server([hl(1)], (r) => (r.method === "DELETE" ? apiError(500, "disk full") : undefined));
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(1));
    t.emit("mark", { id: "hl:1" });
    await userEvent.click(button("Delete"));
    expect(await screen.findByRole("status")).toHaveTextContent("The highlight was not deleted: disk full");
    await waitFor(() => expect(t.marks().map((m) => m.id)).toEqual(["hl:1"]));
    await userEvent.click(button("OK"));
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("offers no note for a Kobo highlight and says that it stays there", async () => {
    server([hl(1, { source: "kobo", note: "typed on the Kobo" })]);
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(1));
    t.emit("mark", { id: "hl:1" });
    screen.getByText("Made on the Kobo. Deleting it here leaves it there.");
    screen.getByText("typed on the Kobo");
    expect(screen.queryByRole("button", { name: /note/i })).toBeNull();
    button("Delete");
    button("Copy");
  });

  it("closes on a tap beside it, a page turn and Escape, and ignores search hits", async () => {
    server([hl(1)]);
    const t = show();
    await waitFor(() => expect(t.marks()).toHaveLength(1));
    t.emit("mark", { id: "find:1" });
    expect(screen.queryByRole("toolbar")).toBeNull();
    const closers = [
      () => t.emit("tap", { x: 1, y: 1 }),
      () => t.emit("page", { file: "a", firstSpan: null, page: 2, pages: 3, atEnd: false, cause: "turn" }),
      () => t.emit("key", new KeyboardEvent("keydown", { key: "Escape" })),
    ];
    for (const close of closers) {
      t.emit("mark", { id: "hl:1" });
      screen.getByRole("toolbar", { name: "Highlight" });
      close();
      expect(screen.queryByRole("toolbar")).toBeNull();
    }
  });
});

describe("putting the bar away", () => {
  it("drops the selection on another page, but not on a new layout", () => {
    server();
    const t = show();
    const page = { file: "a", firstSpan: null, page: 2, pages: 3, atEnd: false } as const;
    t.select(picked);
    t.emit("page", { ...page, cause: "layout" });
    screen.getByRole("toolbar", { name: "Selected text" });
    t.emit("page", { ...page, cause: "turn" });
    expect(screen.queryByRole("toolbar")).toBeNull();
    expect(t.engine.clearSelection).toHaveBeenCalledTimes(1);
  });

  it("goes with a click beside the page", () => {
    server();
    const t = show();
    t.select(picked);
    fireEvent.click(screen.getByRole("toolbar"));
    screen.getByRole("toolbar", { name: "Selected text" });
    fireEvent.click(document.body);
    expect(screen.queryByRole("toolbar")).toBeNull();
    expect(t.engine.clearSelection).toHaveBeenCalledTimes(1);
  });

  it("goes with Escape from the window, which then leaves the key alone", () => {
    server();
    const t = show();
    const seen: boolean[] = [];
    // The window's own listener, added before the layer's.
    const own = (e: KeyboardEvent) => seen.push(e.defaultPrevented);
    window.addEventListener("keydown", own);
    t.select(picked);
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(screen.queryByRole("toolbar")).toBeNull();
    // With no bar up, Escape is the window's.
    fireEvent.keyDown(document.body, { key: "Escape" });
    window.removeEventListener("keydown", own);
    expect(seen).toEqual([true, false]);
  });
});

describe("the panel", () => {
  const items = [
    hl(1, { source: "kobo", note: "from the sofa" }),
    hl(2, { chapterTitle: null }),
    hl(3, { range: null, source: "kobo", chapterTitle: "Lost" }),
  ];

  it("lists them with chapter and where they were made", async () => {
    server(items);
    const t = show({ panel: "highlights" });
    const panel = screen.getByRole("complementary", { name: "Highlights" });
    await within(panel).findByText("Made-up line 1");
    expect([...panel.querySelectorAll(".reader-hl-hit small")].map((e) => e.textContent)).toEqual([
      "The Harbour · Kobo",
      "Web reader",
      "Lost · Kobo · not found in the text",
    ]);
    within(panel).getByText("from the sofa");
    await userEvent.click(within(panel).getByRole("button", { name: "Close panel" }));
    expect(t.openPanel).toHaveBeenCalledWith(null);
  });

  it("looks a highlight up", async () => {
    server(items);
    const t = show({ panel: "highlights" });
    await userEvent.click(await screen.findByRole("button", { name: /Made-up line 2/ }));
    expect(t.lookUp).toHaveBeenCalledWith({ kind: "range", range: asServer(range(2, 7)) });
    expect(screen.getByRole("button", { name: /Made-up line 3/ })).toBeDisabled();
  });

  it("says when there are none, and when they could not be loaded", async () => {
    server([], (r) => (r.method === "GET" && sent("GET", list).length === 1 ? apiError(500, "database is locked") : undefined));
    show({ panel: "highlights" });
    expect(await screen.findByRole("alert")).toHaveTextContent("The highlights could not be loaded: database is locked.");
    await userEvent.click(button("Try again"));
    await screen.findByText("No highlights in this book yet. Select text to make one.");
  });
});

describe("without signal", () => {
  const offline = (r: Req) => (r.method === "GET" ? undefined : Promise.reject(new TypeError("Load failed")));

  it("keeps a highlight in this browser and sends it once later", async () => {
    server([], offline);
    const t = show({ panel: "highlights" });
    t.select(picked);
    await userEvent.click(button("Highlight"));
    await screen.findByText("Not on the server yet");
    const stored = JSON.parse(localStorage.getItem(UNSENT_KEY)!) as Unsent[];
    expect(stored).toEqual([{ bookId: 7, id: expect.stringMatching(uuid), range: range(0, 12), text: WORDS, note: null }]);
    expect(t.marks()).toEqual([{ id: `hl:new:${stored[0].id}`, range: range(0, 12), style: "highlight" }]);

    server();
    act(() => useConnection.setState({ link: "live" }));
    await waitFor(() => expect(localStorage.getItem(UNSENT_KEY)).toBeNull());
    const posts = sent("POST", list);
    expect(posts.map((p) => (p.body as Unsent).id)).toEqual([stored[0].id, stored[0].id]);
    await waitFor(() => expect(screen.queryByText("Not on the server yet")).toBeNull());
    expect(screen.getAllByText(WORDS)).toHaveLength(1);
  });

  it("sends what an earlier window left, of any book", async () => {
    unsent.add(waiting({ bookId: 9, note: "from yesterday" }));
    server();
    show();
    await waitFor(() => expect(unsent.list()).toEqual([]));
    expect(writes()).toEqual([write("POST", "/api/reader/9/highlights", { id: waiting().id, range: range(0, 12), text: WORDS, note: "from yesterday" })]);
  });

  it("tries again every few seconds while something waits", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    unsent.add(waiting());
    server([], offline);
    show();
    await waitFor(() => expect(sent("POST", list)).toHaveLength(1));
    server();
    await act(() => vi.advanceTimersByTimeAsync(RESEND_MS));
    await waitFor(() => expect(unsent.list()).toEqual([]));
  });

  it("tries again when the window is looked at again", async () => {
    unsent.add(waiting());
    server([], offline);
    show();
    await waitFor(() => expect(sent("POST", list)).toHaveLength(1));
    server();
    act(() => void window.dispatchEvent(new Event("online")));
    await waitFor(() => expect(unsent.list()).toEqual([]));
  });

  it("waits with sending while a note is written, and sends it with the note after", async () => {
    unsent.add(waiting());
    server([], offline);
    const t = show();
    await waitFor(() => expect(sent("POST", list)).toHaveLength(1));
    t.emit("mark", { id: `hl:new:${waiting().id}` });
    await userEvent.click(button("Add note"));
    await userEvent.type(screen.getByRole("textbox"), "a long thought");

    server(); // the signal is back
    act(() => useConnection.setState({ link: "live" }));
    act(() => void window.dispatchEvent(new Event("online")));
    await act(() => new Promise((r) => setTimeout(r, 50)));
    expect(screen.getByRole("textbox")).toHaveValue("a long thought");
    expect(writes()).toHaveLength(1); // only the one without signal

    await userEvent.click(button("Save"));
    await waitFor(() => expect(unsent.list()).toEqual([]));
    expect(writes().slice(1)).toEqual([write("POST", list, { id: waiting().id, range: range(0, 12), text: WORDS, note: "a long thought" })]);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("sends one that waits when its note window is cancelled", async () => {
    unsent.add(waiting());
    server([], offline);
    const t = show();
    await waitFor(() => expect(sent("POST", list)).toHaveLength(1));
    t.emit("mark", { id: `hl:new:${waiting().id}` });
    await userEvent.click(button("Add note"));
    server();
    await userEvent.click(button("Cancel"));
    await waitFor(() => expect(unsent.list()).toEqual([]));
  });

  it("changes the note of one that waits", async () => {
    server([], offline);
    const t = show();
    t.select(picked);
    await userEvent.click(button("Highlight"));
    const id = unsent.list()[0].id;
    t.emit("mark", { id: `hl:new:${id}` });
    await userEvent.click(button("Add note"));
    await userEvent.type(screen.getByRole("textbox"), "later");
    await userEvent.click(button("Save"));
    expect(unsent.list()[0].note).toBe("later");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("brings the server's note up to date when its first answer was lost", async () => {
    // The server has it without a note; the note was typed after that.
    const items = server([]);
    const qc = testQueryClient();
    unsent.add(waiting());
    await sendUnsent(qc);
    unsent.add(waiting({ note: "typed while waiting" }));
    await sendUnsent(qc);
    expect(items.map((h) => h.note)).toEqual(["typed while waiting"]);
    expect(writes().map((w) => w.method)).toEqual(["POST", "POST", "PATCH"]);
    expect(unsent.list()).toEqual([]);
  });

  it("sends a note typed while it was on its way", async () => {
    const answer = deferred<Response>();
    const items = server([], (r) => (r.method === "POST" ? answer.promise : undefined));
    unsent.add(waiting());
    const done = sendUnsent(testQueryClient());
    await waitFor(() => expect(sent("POST", list)).toHaveLength(1));
    unsent.patch(waiting().id, { note: "just now" });
    items.push(hl(100, { range: asServer(picked), text: WORDS }));
    answer.resolve(json(items[0]));
    await done;
    expect(writes().slice(1)).toEqual([write("PATCH", `${list}/100`, { note: "just now" })]);
    expect(unsent.list()).toEqual([]);
  });

  it("deletes on the server one deleted while it was waiting", async () => {
    server([], offline);
    const t = show({ panel: "highlights" });
    t.select(picked);
    await userEvent.click(button("Highlight"));
    const id = unsent.list()[0].id;
    t.emit("mark", { id: `hl:new:${id}` });
    await userEvent.click(button("Delete"));
    expect(t.marks()).toEqual([]);
    expect(screen.queryByText(WORDS)).toBeNull();
    // The server may have it, so the deletion is remembered.
    expect(unsent.list()).toEqual([expect.objectContaining({ id, deleted: true })]);

    const items = server();
    await act(() => sendUnsent(t.qc));
    expect(writes().slice(-2)).toEqual([
      write("POST", list, { id, range: range(0, 12), text: WORDS, note: null }),
      write("DELETE", "/api/highlights/100"),
    ]);
    expect(items).toEqual([]);
    expect(unsent.list()).toEqual([]);
    expect(t.marks()).toEqual([]);
  });

  it("keeps one the server refuses, says why and lets it be deleted", async () => {
    server([], (r) => (r.method === "POST" ? apiError(404, "no KEPUB for this book") : undefined));
    const t = show({ panel: "highlights" });
    t.select(picked);
    await userEvent.click(button("Highlight"));
    await screen.findByText("Not saved: no KEPUB for this book");
    expect(unsent.list()).toHaveLength(1);
    expect(t.marks()).toHaveLength(1);
    server([], () => apiError(404, "no KEPUB for this book"));
    await userEvent.click(within(screen.getByRole("complementary")).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(unsent.list()).toEqual([]));
    expect(t.marks()).toEqual([]);
  });

  it("goes on with the others after a refused one, and stops at no answer", async () => {
    server([], (r) => (r.path === list ? apiError(400, "bad range") : r.path === "/api/reader/8/highlights" ? offline(r) : undefined));
    unsent.add(waiting({ id: "a" }));
    unsent.add(waiting({ id: "b", bookId: 8 }));
    unsent.add(waiting({ id: "c", bookId: 9 }));
    await sendUnsent(testQueryClient());
    expect(writes().map((w) => w.path)).toEqual([list, "/api/reader/8/highlights"]);
    expect(unsent.list().map((u) => [u.id, u.refused])).toEqual([["a", "bad range"], ["b", undefined], ["c", undefined]]);
  });

  it("works while the browser takes nothing into its storage", async () => {
    server([], offline);
    const full = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("full", "QuotaExceededError");
    });
    const t = show({ panel: "highlights" });
    t.select(picked);
    await userEvent.click(button("Highlight"));
    await screen.findByText("Not on the server yet");
    expect(unsent.list()).toHaveLength(1);
    full.mockRestore();
    server();
    await act(() => sendUnsent(t.qc));
    expect(unsent.list()).toEqual([]);
  });

  it("follows what another reader window wrote", async () => {
    server([], offline);
    const t = show();
    localStorage.setItem(UNSENT_KEY, JSON.stringify([waiting()]));
    act(() => void window.dispatchEvent(new StorageEvent("storage", { key: UNSENT_KEY })));
    expect(t.marks().map((m) => m.id)).toEqual([`hl:new:${waiting().id}`]);
  });

  it("makes ids of the right shape, each new", () => {
    const ids = Array.from({ length: 50 }, newHighlightId);
    for (const id of ids) expect(id).toMatch(uuid);
    expect(new Set(ids).size).toBe(50);
  });
});
