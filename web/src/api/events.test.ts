// The SSE client (api/events.ts): which queries each event refreshes or patches, resync, Last-Event-ID reconnects, the ping watchdog and wake-up reconnects.
import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Job, JobTask } from "./client";
import { keys } from "./keys";
import { FakeEventSource } from "../test/eventsource";
import { job } from "../test/data";

type Events = typeof import("./events");
type Conn = typeof import("../state/connection");

let events: Events;
let conn: Conn["useConnection"];
let qc: QueryClient;
let stop: () => void;

// Every kind of query the UI keeps, so a test can see which ones an event touches.
const ALL_KEYS = {
  bookList: keys.booksList({ sort: "added" }),
  book7: keys.book(7),
  book8: keys.book(8),
  stats7: keys.bookStats(7),
  stats8: keys.bookStats(8),
  review7: keys.ownReview(7),
  shelves: ["books", "shelves", "list"],
  homeReading: ["books", "home", "reading"],
  search: ["books", "search", "dune", "", 0],
  prefLayout: keys.pref("web.home.layout"),
  prefOther: keys.pref("web.other"),
  review: [...keys.review, "all"],
  hcLists: ["hardcover", "lists"],
  hcSearch: keys.hcSearch("dune"),
  hcPreview: [...keys.hcSyncPreview, { enabled: true }],
  kobo: keys.kobo,
  koboActivity: keys.koboActivity,
  highlights: [...keys.highlights, "widget", "quote"],
  readerBook: keys.readerBook(7),
  readerPlace: keys.readerPlace(7),
  readerPlaceOther: keys.readerPlace(8),
  readerHighlights: keys.readerHighlights(7),
  logsList: [...keys.logs, "list", {}],
  logsSettings: [...keys.logs, "settings"],
  health: keys.health,
} as const;
type Name = keyof typeof ALL_KEYS;

function fill() {
  for (const k of Object.values(ALL_KEYS)) qc.setQueryData(k, { cached: true });
}

/** Names of the cached queries that are now invalidated (would refetch). */
function invalidated(): Name[] {
  return (Object.keys(ALL_KEYS) as Name[]).filter((n) => qc.getQueryState(ALL_KEYS[n])?.isInvalidated);
}

beforeEach(async () => {
  vi.useFakeTimers();
  vi.stubGlobal("EventSource", FakeEventSource);
  FakeEventSource.all = [];
  vi.resetModules(); // the module keeps a timer of its own between calls
  events = await import("./events");
  conn = (await import("../state/connection")).useConnection;
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  fill();
  stop = events.startEventStream(qc);
});

afterEach(() => {
  stop();
  qc.clear();
});

/** The stream is up and the first hello has been handled (which refreshes everything once). */
function live() {
  FakeEventSource.last.emit("hello", { version: "1.2.3" }, 1);
  qc.getQueryCache().clear();
  fill();
}

describe("connecting", () => {
  it("opens /api/events once and shows the link as connecting, then live with the server version", () => {
    expect(FakeEventSource.all).toHaveLength(1);
    expect(new URL(FakeEventSource.last.url, location.href).pathname).toBe("/api/events");
    expect(FakeEventSource.last.url).not.toContain("lastEventId");
    expect(conn.getState().link).toBe("connecting");
    FakeEventSource.last.emit("hello", { version: "1.2.3" }, 1);
    expect(conn.getState()).toMatchObject({ link: "live", serverVersion: "1.2.3" });
  });

  it("refreshes what is on screen when the stream comes back after an outage", () => {
    live();
    FakeEventSource.last.fail(false); // browser retries by itself
    expect(conn.getState().link).toBe("offline");
    expect(invalidated()).toEqual([]);
    FakeEventSource.last.emit("hello", { version: "1.2.3" }, 2);
    expect(conn.getState().link).toBe("live");
    expect(invalidated()).toEqual(Object.keys(ALL_KEYS));
  });

  it("does not refetch everything on a hello while already live", () => {
    live();
    FakeEventSource.last.emit("hello", { version: "1.2.3" }, 2);
    expect(invalidated()).toEqual([]);
  });
});

describe("what each event refreshes", () => {
  beforeEach(live);
  const es = () => FakeEventSource.last;

  it("library: every book query (lists, shelves, home, search), the changed books, Kobo counts and highlights", () => {
    es().emit("library", { action: "updated", bookIds: [7] }, 5);
    expect(invalidated().sort()).toEqual(
      (["bookList", "book7", "book8", "stats7", "stats8", "review7", "shelves", "homeReading", "search", "kobo", "koboActivity", "highlights", "readerBook", "readerHighlights"] as Name[]).sort(),
    );
  });

  // Codex's reader audit, 2026-12-23: an open reader reports every few seconds.
  it("library, only read further: not the book in the reader and no highlights", () => {
    es().emit("library", { action: "updated", bookIds: [7], reading: true }, 5);
    expect(invalidated().sort()).toEqual(
      (["bookList", "book7", "book8", "stats7", "stats8", "review7", "shelves", "homeReading", "search", "kobo", "koboActivity"] as Name[]).sort(),
    );
  });

  it("library, another book: not the one in the reader; for any book it is", () => {
    es().emit("library", { action: "updated", bookIds: [8] }, 5);
    expect(invalidated()).toContain("highlights");
    expect(invalidated()).not.toContain("readerBook");
    expect(invalidated()).not.toContain("readerHighlights");
    // In a burst, one real change of the book is enough.
    es().emit("library", { action: "updated", bookIds: [7], reading: true }, 6);
    es().emit("library", { action: "updated", bookIds: [7] }, 7);
    vi.advanceTimersByTime(events.BURST_MS);
    expect(invalidated()).toEqual(expect.arrayContaining(["readerBook", "readerHighlights"]));
    vi.advanceTimersByTime(events.BURST_MS * 4);
    fill();
    es().emit("library", { action: "updated", bookIds: [] }, 8);
    expect(invalidated()).toEqual(expect.arrayContaining(["readerBook", "readerHighlights"]));
  });

  it("refreshes Review when a removal is part of a library burst", () => {
    es().emit("library", { action: "updated", bookIds: [1] }, 5);
    expect(invalidated()).not.toContain("review");
    es().emit("library", { action: "removed", bookIds: [2] }, 6);
    es().emit("library", { action: "updated", bookIds: [3] }, 7);
    vi.advanceTimersByTime(events.BURST_MS);
    expect(invalidated()).toContain("review");
  });

  // PERF-05: the books prefix already covers every book's detail, so a
  // 1,000-book event is three invalidations, not 1,003.
  it("library: one pass for any number of books, no per-book invalidation", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");
    es().emit("library", { action: "updated", bookIds: Array.from({ length: 1000 }, (_, i) => i + 1) }, 5);
    expect(spy).toHaveBeenCalledTimes(3);
  });

  it("library: a burst of events is gathered into one more pass, nothing is lost", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");
    es().emit("library", { action: "updated", bookIds: [1] }, 5); // at once
    expect(spy).toHaveBeenCalledTimes(3);
    qc.getQueryCache().clear();
    fill();
    for (let i = 0; i < 100; i++) es().emit("library", { action: "updated", bookIds: [i + 2] }, 6 + i);
    expect(spy).toHaveBeenCalledTimes(3);
    expect(invalidated()).toEqual([]);
    vi.advanceTimersByTime(events.BURST_MS);
    expect(spy).toHaveBeenCalledTimes(6);
    expect(invalidated()).toEqual(expect.arrayContaining(["bookList", "book7", "kobo", "highlights"]));
    vi.advanceTimersByTime(events.BURST_MS * 4); // quiet again: the next event is at once
    es().emit("library", { action: "added", bookIds: [500] }, 200);
    expect(spy).toHaveBeenCalledTimes(9);
  });

  it("prefs: only that preference", () => {
    es().emit("prefs", { key: "web.home.layout" }, 5);
    expect(invalidated()).toEqual(["prefLayout"]);
  });

  it("place: only that book's place in the reader, not the other book's", () => {
    es().emit("place", { bookId: 7 }, 5);
    expect(invalidated()).toEqual(["readerPlace"]);
  });

  it("review: the review queue", () => {
    es().emit("review", {}, 5);
    expect(invalidated()).toEqual(["review"]);
  });

  it("hardcover lists: Hardcover data, the home widgets, and the book lists and shelves that can follow a list, but not searches", () => {
    es().emit("hardcover", { what: "lists" }, 5);
    expect(invalidated().sort()).toEqual((["hcLists", "hcPreview", "homeReading", "bookList", "shelves"] as Name[]).sort());
  });

  // BS-47 / PERF-01: a sync run sends one event per book it compared; the
  // preview, which compares every book, is asked again once the run ends.
  it("hardcover sync: the preview only when a run ends, not after each book", () => {
    es().emit("hardcover", { what: "sync", bookIds: [7] }, 5);
    expect(invalidated()).not.toContain("hcPreview");
    fill();
    vi.advanceTimersByTime(events.BURST_MS);
    es().emit("hardcover", { what: "sync" }, 6);
    expect(invalidated()).toContain("hcPreview");
    fill();
    vi.advanceTimersByTime(events.BURST_MS);
    es().emit("hardcover", { what: "matches", bookIds: [7] }, 7);
    expect(invalidated()).toContain("hcPreview");
  });

  // BS-53: a Hardcover-only change (a review edited there) reaches the open book page.
  it("hardcover sync of one book: also that book's figures and review, not other books or lists", () => {
    es().emit("hardcover", { what: "sync", bookIds: [7] }, 5);
    expect(invalidated().sort()).toEqual((["hcLists", "homeReading", "stats7", "review7"] as Name[]).sort());
  });

  it("hardcover change for any book: every book page's figures and review", () => {
    es().emit("hardcover", { what: "userBooks" }, 5);
    expect(invalidated().sort()).toEqual((["hcLists", "hcPreview", "homeReading", "stats7", "stats8", "review7"] as Name[]).sort());
  });

  it("hardcover: a burst is gathered into one more pass that covers every event in it", () => {
    es().emit("hardcover", { what: "status" }, 5); // at once
    expect(invalidated().sort()).toEqual((["hcLists", "hcPreview", "homeReading"] as Name[]).sort());
    qc.getQueryCache().clear();
    fill();
    const spy = vi.spyOn(qc, "invalidateQueries");
    es().emit("hardcover", { what: "lists", listIds: [1] }, 6);
    for (let i = 0; i < 30; i++) es().emit("hardcover", { what: "sync", bookIds: [7] }, 7 + i);
    expect(spy).not.toHaveBeenCalled();
    vi.advanceTimersByTime(events.BURST_MS);
    // book 7's page, not book 8's; the book lists because of the "lists" event; the home widgets a little later
    expect(invalidated().sort()).toEqual((["hcLists", "hcPreview", "bookList", "shelves", "stats7", "review7"] as Name[]).sort());
    expect(spy).toHaveBeenCalledTimes(7);
  });

  it("hardcover: one event for any book in a burst refreshes every book page", () => {
    es().emit("hardcover", { what: "status" }, 5);
    qc.getQueryCache().clear();
    fill();
    es().emit("hardcover", { what: "sync", bookIds: [7] }, 6);
    es().emit("hardcover", { what: "userBooks" }, 7);
    vi.advanceTimersByTime(events.BURST_MS);
    expect(invalidated()).toEqual(expect.arrayContaining(["stats7", "stats8", "review7"]));
  });

  it("hardcover: a sync run refreshes the home widgets at once, then at most every HOME_BURST_MS, and once after its last event", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");
    const home = () => spy.mock.calls.filter(([f]) => JSON.stringify(f?.queryKey) === '["books","home"]').length;
    const step = events.HOME_BURST_MS / 4;
    for (let i = 0; i < 12; i++) { // one book every half second
      es().emit("hardcover", { what: "sync", bookIds: [i + 1] }, 5 + i);
      if (i === 0) expect(home()).toBe(1);
      vi.advanceTimersByTime(step);
    }
    expect(home()).toBe(4); // 0, 2, 4 and 6 s instead of 12
    qc.getQueryCache().clear();
    fill();
    es().emit("hardcover", { what: "sync" }, 50); // the last one is not lost
    expect(invalidated()).not.toContain("homeReading");
    vi.advanceTimersByTime(events.HOME_BURST_MS);
    expect(invalidated()).toContain("homeReading");
    vi.advanceTimersByTime(events.HOME_BURST_MS * 5);
    expect(home()).toBe(5); // quiet: nothing more
  });

  it("hardcover: nothing gathered is refreshed after the stream was stopped", () => {
    es().emit("hardcover", { what: "status" }, 5);
    es().emit("hardcover", { what: "lists" }, 6);
    const spy = vi.spyOn(qc, "invalidateQueries");
    stop();
    vi.advanceTimersByTime(events.HOME_BURST_MS * 2);
    expect(spy).not.toHaveBeenCalled();
  });

  it("kobo: the Kobo page", () => {
    es().emit("kobo", {}, 5);
    expect(invalidated().sort()).toEqual((["kobo", "koboActivity"] as Name[]).sort());
  });

  // BS-53: the book page's highlight count lives with the book's figures, under "books".
  it("highlights for one book: everything under highlights and that book's figures", () => {
    es().emit("highlights", { bookIds: [7] }, 5);
    expect(invalidated().sort()).toEqual((["highlights", "kobo", "readerHighlights", "stats7"] as Name[]).sort());
  });

  it("highlights for any book: every book page's figures, but no book lists", () => {
    es().emit("highlights", { bookIds: [] }, 5);
    expect(invalidated().sort()).toEqual((["highlights", "kobo", "readerHighlights", "stats7", "stats8"] as Name[]).sort());
  });

  it("highlights for many books: one pass over the figures instead of one per book", () => {
    const spy = vi.spyOn(qc, "invalidateQueries");
    es().emit("highlights", { bookIds: Array.from({ length: events.PER_BOOK_MAX + 1 }, (_, i) => i + 1) }, 5);
    expect(spy).toHaveBeenCalledTimes(3);
    expect(invalidated().sort()).toEqual((["highlights", "kobo", "readerHighlights", "stats7", "stats8"] as Name[]).sort());
  });

  it("highlights: a burst gathers the books of every event", () => {
    es().emit("highlights", { bookIds: [1] }, 5);
    qc.getQueryCache().clear();
    fill();
    es().emit("highlights", { bookIds: [7] }, 6);
    es().emit("highlights", { bookIds: [8] }, 7);
    expect(invalidated()).toEqual([]);
    vi.advanceTimersByTime(events.BURST_MS);
    expect(invalidated().sort()).toEqual((["highlights", "kobo", "readerHighlights", "stats7", "stats8"] as Name[]).sort());
  });

  it("shelves: shelves and book lists (they live under books)", () => {
    es().emit("shelves", {}, 5);
    expect(invalidated()).toEqual(expect.arrayContaining(["shelves", "bookList"]));
    expect(invalidated()).not.toContain("prefLayout");
    expect(invalidated()).not.toContain("hcLists");
  });

  it("log: the log list and the Kobo page's mini log, not the log settings", () => {
    es().emit("log", {}, 5);
    expect(invalidated().sort()).toEqual((["logsList", "koboActivity"] as Name[]).sort());
  });

  it("resync: everything", () => {
    es().emit("resync", {}, 5);
    expect(invalidated()).toEqual(Object.keys(ALL_KEYS));
  });
});

describe("job events", () => {
  beforeEach(live);

  it("patch the jobs list in place, newest id first, without a refetch", () => {
    const old = job({ id: 10, status: "done", progress: 1 });
    const running = job({ id: 11, status: "running", progress: 0.2 });
    qc.setQueryData(keys.jobs, { items: [running, old] });
    FakeEventSource.last.emit("job", { job: { ...running, progress: 0.6, message: "3 of 5" } }, 6);
    FakeEventSource.last.emit("job", { job: job({ id: 12, status: "queued" }) }, 7);
    const items = qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items;
    expect(items.map((j) => j.id)).toEqual([12, 11, 10]);
    expect(items[1]).toMatchObject({ progress: 0.6, message: "3 of 5" });
    expect(qc.getQueryState(keys.jobs)!.isInvalidated).toBe(false);
  });

  // BS-38: a quick import's own events beat the upload's 202 answer.
  it("a late queued snapshot never turns a finished job back (upload answer after the events)", () => {
    qc.setQueryData(keys.jobs, { items: [] });
    FakeEventSource.last.emit("job", { job: job({ id: 5, status: "running", progress: 0.5 }) }, 6);
    FakeEventSource.last.emit("job", { job: job({ id: 5, status: "done", progress: 1, result: { failed: [{ file: "x.pdf", error: "not an EPUB" }] } }) }, 7);
    events.upsertJob(qc, job({ id: 5, status: "queued", progress: 0 })); // the HTTP answer
    const shown = qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items;
    expect(shown).toHaveLength(1);
    expect(shown[0]).toMatchObject({ status: "done", progress: 1, result: { failed: [{ file: "x.pdf" }] } });
  });

  it("a later stage replaces an earlier one, and a finished job can still change its end", () => {
    qc.setQueryData(keys.jobs, { items: [job({ id: 5, status: "queued" })] });
    events.upsertJob(qc, job({ id: 5, status: "running", progress: 0.3 }));
    expect(qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items[0].status).toBe("running");
    events.upsertJob(qc, job({ id: 5, status: "queued" }));
    expect(qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items[0].status).toBe("running");
    events.upsertJob(qc, job({ id: 5, status: "canceled" })); // cancel shown at once
    events.upsertJob(qc, job({ id: 5, status: "running", progress: 0.4 })); // a progress event already on its way
    expect(qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items[0].status).toBe("canceled");
    events.upsertJob(qc, job({ id: 5, status: "done", progress: 1 })); // it finished before the cancel landed
    expect(qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items[0].status).toBe("done");
  });

  // PERF-04: progress events come without params; what the list already has stays.
  it("keep a job's params when a progress event leaves them out", () => {
    const run = job({ id: 30, kind: "index", status: "running", progress: 0.1, params: { ids: [1, 2, 3] } });
    qc.setQueryData(keys.jobs, { items: [run] });
    qc.setQueryData(keys.runningJobs, [run]);
    const { params: _, ...progress } = { ...run, progress: 0.5 };
    FakeEventSource.last.emit("job", { job: progress }, 6);
    expect(qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items[0]).toMatchObject({ progress: 0.5, params: { ids: [1, 2, 3] } });
    expect(qc.getQueryData<Job[]>(keys.runningJobs)![0]).toMatchObject({ progress: 0.5, params: { ids: [1, 2, 3] } });
  });

  it("keep at most the first fetch's number of finished jobs, but every running or queued one", () => {
    const finished = Array.from({ length: events.JOBS_KEPT }, (_, i) => job({ id: 1000 - i, status: "done", progress: 1 }));
    const waiting = job({ id: 1, status: "queued" });
    qc.setQueryData(keys.jobs, { items: [...finished, waiting] });
    FakeEventSource.last.emit("job", { job: job({ id: 2000, status: "done", progress: 1 }) }, 6);
    const items = qc.getQueryData<{ items: Job[] }>(keys.jobs)!.items;
    expect(items).toHaveLength(events.JOBS_KEPT + 1);
    expect(items[0].id).toBe(2000);
    expect(items.map((j) => j.id)).not.toContain(1000 - events.JOBS_KEPT + 1); // the oldest finished one left
    expect(items.at(-1)).toMatchObject({ id: 1, status: "queued" });
  });

  it("leave the jobs list alone while it was never loaded", () => {
    FakeEventSource.last.emit("job", { job: job({ id: 3 }) }, 6);
    expect(qc.getQueryData(keys.jobs)).toBeUndefined();
  });

  it("patch the progress of a task's active run in place", () => {
    const run = job({ id: 21, kind: "import", status: "running", progress: 0.1 });
    const tasks: JobTask[] = [{ key: "import", kind: "import", title: "Import", recurring: false, runs: 1, failedRuns: 0, active: run } as JobTask];
    qc.setQueryData(keys.jobTasks, tasks);
    FakeEventSource.last.emit("job", { job: { ...run, progress: 0.7 } }, 6);
    expect(qc.getQueryData<JobTask[]>(keys.jobTasks)![0].active?.progress).toBe(0.7);
    vi.advanceTimersByTime(2000);
    expect(qc.getQueryState(keys.jobTasks)!.isInvalidated).toBe(false);
  });

  it("refetch the task list for a new or finished run, at most once a second", () => {
    const run = job({ id: 21, kind: "import", status: "running", progress: 0.1 });
    qc.setQueryData(keys.jobTasks, [{ key: "import", kind: "import", title: "Import", recurring: false, runs: 1, failedRuns: 0, active: run }]);
    const spy = vi.spyOn(qc, "invalidateQueries");
    FakeEventSource.last.emit("job", { job: { ...run, status: "done", progress: 1 } }, 6);
    FakeEventSource.last.emit("job", { job: job({ id: 22, status: "queued" }) }, 7);
    FakeEventSource.last.emit("job", { job: job({ id: 23, status: "queued" }) }, 8);
    const taskCalls = () => spy.mock.calls.filter(([f]) => JSON.stringify(f?.queryKey) === JSON.stringify(keys.jobTasks));
    expect(taskCalls()).toHaveLength(0);
    vi.advanceTimersByTime(1000);
    expect(taskCalls()).toHaveLength(1);
    expect(qc.getQueryState(keys.jobTasks)!.isInvalidated).toBe(true);
  });
});

describe("reconnecting", () => {
  it("starts over after the browser gave up, after a pause, from the last event id seen", () => {
    live();
    const first = FakeEventSource.last;
    first.emit("library", { action: "updated", bookIds: [] }, 5);
    first.emit("ping", {}, 9);
    first.emit("review", {}, 7); // ids only move forward
    first.fail(true);
    expect(conn.getState().link).toBe("offline");
    vi.advanceTimersByTime(2900);
    expect(FakeEventSource.all).toHaveLength(1);
    vi.advanceTimersByTime(200);
    expect(FakeEventSource.all).toHaveLength(2);
    expect(new URL(FakeEventSource.last.url, location.href).searchParams.get("lastEventId")).toBe("9");
  });

  it("leaves retrying to the browser while it is still connecting", () => {
    live();
    FakeEventSource.last.fail(false);
    vi.advanceTimersByTime(10_000);
    expect(FakeEventSource.all).toHaveLength(1);
  });

  it("keeps a stream that gets a ping every 20 s", () => {
    live();
    for (let t = 0; t < 10; t++) {
      vi.advanceTimersByTime(20_000);
      FakeEventSource.last.emit("ping", {}, 0);
    }
    expect(FakeEventSource.all).toHaveLength(1);
  });

  it("reopens a stream that went silent (Safari tab sleep) within about a minute, picking up after the last id", () => {
    live();
    FakeEventSource.last.emit("job", { job: job({ id: 1 }) }, 42);
    const first = FakeEventSource.last;
    vi.advanceTimersByTime(45_000);
    expect(FakeEventSource.all).toHaveLength(1); // not yet: a ping may be late
    vi.advanceTimersByTime(30_000);
    expect(FakeEventSource.all).toHaveLength(2);
    expect(first.closed).toBe(true);
    expect(conn.getState().link).toBe("connecting");
    expect(new URL(FakeEventSource.last.url, location.href).searchParams.get("lastEventId")).toBe("42");
  });

  it("does not reopen while the tab is hidden, and checks again when it is shown", () => {
    live();
    let state: DocumentVisibilityState = "hidden";
    vi.spyOn(document, "visibilityState", "get").mockImplementation(() => state);
    vi.advanceTimersByTime(120_000);
    expect(FakeEventSource.all).toHaveLength(1);
    state = "visible";
    document.dispatchEvent(new Event("visibilitychange"));
    expect(FakeEventSource.all).toHaveLength(2);
  });

  it("reopens at once when the page comes back from the back/forward cache", () => {
    live();
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }));
    expect(FakeEventSource.all).toHaveLength(2);
    expect(FakeEventSource.all[0].closed).toBe(true);
  });

  it("keeps a fresh stream on an ordinary pageshow or focus", () => {
    live();
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: false }));
    window.dispatchEvent(new Event("focus"));
    expect(FakeEventSource.all).toHaveLength(1);
  });

  it("reopens a stale stream on focus", () => {
    live();
    vi.setSystemTime(Date.now() + 60_000); // time passed while timers were throttled
    window.dispatchEvent(new Event("focus"));
    expect(FakeEventSource.all).toHaveLength(2);
  });

  it("reopens at once when the network comes back", () => {
    live();
    window.dispatchEvent(new Event("online"));
    expect(FakeEventSource.all).toHaveLength(2);
    expect(FakeEventSource.all[0].closed).toBe(true);
  });

  it("stops everything when stopped: stream closed, no more reconnects", () => {
    live();
    stop();
    expect(FakeEventSource.last.closed).toBe(true);
    window.dispatchEvent(new Event("online"));
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }));
    vi.advanceTimersByTime(300_000);
    expect(FakeEventSource.all).toHaveLength(1);
  });

  it("does not start over after a failure once stopped", () => {
    live();
    const es = FakeEventSource.last;
    stop();
    es.fail(true);
    vi.advanceTimersByTime(10_000);
    expect(FakeEventSource.all).toHaveLength(1);
  });
});
