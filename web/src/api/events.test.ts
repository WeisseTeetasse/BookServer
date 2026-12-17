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
  shelves: ["books", "shelves", "list"],
  homeReading: ["books", "home", "reading"],
  search: ["books", "search", "dune", "", 0],
  prefLayout: keys.pref("web.home.layout"),
  prefOther: keys.pref("web.other"),
  review: [...keys.review, "all"],
  hcLists: ["hardcover", "lists"],
  hcSearch: keys.hcSearch("dune"),
  kobo: keys.kobo,
  koboActivity: keys.koboActivity,
  highlights: [...keys.highlights, "widget", "quote"],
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
      (["bookList", "book7", "book8", "shelves", "homeReading", "search", "kobo", "koboActivity", "highlights"] as Name[]).sort(),
    );
  });

  it("prefs: only that preference", () => {
    es().emit("prefs", { key: "web.home.layout" }, 5);
    expect(invalidated()).toEqual(["prefLayout"]);
  });

  it("review: the review queue", () => {
    es().emit("review", {}, 5);
    expect(invalidated()).toEqual(["review"]);
  });

  it("hardcover: Hardcover data and the home widgets, but not Hardcover searches", () => {
    es().emit("hardcover", {}, 5);
    expect(invalidated().sort()).toEqual((["hcLists", "homeReading"] as Name[]).sort());
  });

  it("kobo: the Kobo page", () => {
    es().emit("kobo", {}, 5);
    expect(invalidated().sort()).toEqual((["kobo", "koboActivity"] as Name[]).sort());
  });

  it("highlights: everything under highlights", () => {
    es().emit("highlights", {}, 5);
    expect(invalidated()).toEqual(["highlights"]);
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
