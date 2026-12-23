// Keeps the query cache in step with the server through GET /api/events.
// Components never subscribe to events themselves; they read queries, and
// this module patches or invalidates those queries as events arrive.
import type { QueryClient } from "@tanstack/react-query";
import type { QueryKey } from "@tanstack/react-query";
import { API_ORIGIN, type HardcoverEvent, type HelloEvent, type HighlightsEvent, type Job, type JobEvent, type JobTask, type LibraryEvent, type PlaceEvent, type PrefsEvent } from "./client";
import { keys } from "./keys";
import { useConnection } from "../state/connection";

/** How far a job is in its life; it only ever moves forward (a restart requeue comes with a full refetch). */
const STAGE: Record<Job["status"], number> = { queued: 0, running: 1, done: 2, failed: 2, canceled: 2 };

/**
 * The newer of two snapshots of one job. Snapshots reach the cache by two
 * roads, the event stream and HTTP answers (an upload's 202 carries the job
 * as it was when queued), so an older one can arrive last: a snapshot from
 * an earlier stage never replaces a later one (BS-38). Progress events leave
 * the job's params out (PERF-04); the cached params are kept then.
 */
export function newerJob(old: Job | undefined, next: Job): Job {
  if (!old) return next;
  if (STAGE[next.status] < STAGE[old.status]) return old;
  return next.params !== undefined || old.params === undefined ? next : { ...next, params: old.params };
}

/** Finished jobs the live list keeps, like the first fetch (`limit: 100`); running and queued ones always stay. */
export const JOBS_KEPT = 100;

export function upsertJob(qc: QueryClient, job: Job) {
  qc.setQueryData<{ items: Job[] }>(keys.jobs, (old) => {
    if (!old) return old; // not loaded yet; the first fetch will include it
    const i = old.items.findIndex((j) => j.id === job.id);
    if (i >= 0) {
      const merged = newerJob(old.items[i], job);
      return merged === old.items[i] ? old : { items: old.items.with(i, merged) }; // same id, same place
    }
    const items = [job, ...old.items].sort((a, b) => b.id - a.id);
    let finished = 0;
    return { items: items.filter((j) => STAGE[j.status] < 2 || ++finished <= JOBS_KEPT) };
  });
}

/**
 * Keeps the task list (GET /jobs/tasks) and the running runs live: progress
 * of a run they already show is patched in place; anything else (a new run, a finished one) makes
 * it refetch, at most once a second. Which task a job belongs to is the
 * server's business, so the cache is never regrouped here.
 */
let tasksTimer: number | undefined;
export function patchJobTasks(qc: QueryClient, job: Job) {
  const running = qc.getQueryData<Job[]>(keys.runningJobs);
  const r = running?.findIndex((j) => j.id === job.id) ?? -1;
  const items = qc.getQueryData<JobTask[]>(keys.jobTasks);
  const i = items?.findIndex((t) => t.active?.id === job.id) ?? -1;
  // Progress of a run already on screen: patch it in place. A run the
  // running list does not have yet (it just started) makes it refetch.
  if (job.status === "running" && (r >= 0 || i >= 0)) {
    if (running && r >= 0) qc.setQueryData<Job[]>(keys.runningJobs, running.with(r, newerJob(running[r], job)));
    if (items && i >= 0) qc.setQueryData<JobTask[]>(keys.jobTasks, items.with(i, { ...items[i], active: newerJob(items[i].active!, job) }));
    if (r >= 0 || !running) return;
  }
  // A run that ended leaves the running list at once.
  if (r >= 0 && job.status !== "running" && running) {
    qc.setQueryData<Job[]>(keys.runningJobs, running.filter((j) => j.id !== job.id));
  }
  if (!items && !running) return;
  if (tasksTimer === undefined) {
    tasksTimer = window.setTimeout(() => {
      tasksTimer = undefined;
      qc.invalidateQueries({ queryKey: keys.jobTasks }); // also the running runs
    }, 1000);
  }
}

/** Above this many books an event refreshes the whole part of every book page instead of one key per book. */
export const PER_BOOK_MAX = 20;

/**
 * Refreshes one part of the book page for the books an event names: one key
 * per book, or the part's prefix when the event names none (any book) or
 * too many. Only book pages on screen refetch; the book lists are left alone.
 */
function refreshBookPages(qc: QueryClient, ids: readonly number[], part: (id: number) => QueryKey) {
  if (ids.length === 0 || ids.length > PER_BOOK_MAX) {
    qc.invalidateQueries({ queryKey: part(0).slice(0, -1) });
    return;
  }
  for (const id of ids) qc.invalidateQueries({ queryKey: part(id) });
}

/** Hardcover changes that reach the book page (its review, pages, link); `lists` and `status` do not. */
const HC_BOOK_PAGE = new Set<string>(["userBooks", "matches", "sync", "journal"]);

/**
 * Runs `flush` at once for the first item, then at most once per `ms` with
 * every item that came in meanwhile, so a burst of events costs a few
 * passes over the cache instead of one per event (PERF-05).
 */
function throttled<T>(ms: number, flush: (batch: T[]) => void) {
  let pending: T[] = [];
  let timer: number | undefined;
  const tick = () => {
    if (pending.length === 0) {
      timer = undefined;
      return;
    }
    const batch = pending;
    pending = [];
    flush(batch);
    timer = window.setTimeout(tick, ms);
  };
  const push = (item: T) => {
    if (timer !== undefined) {
      pending.push(item);
      return;
    }
    flush([item]);
    timer = window.setTimeout(tick, ms);
  };
  push.cancel = () => {
    window.clearTimeout(timer);
    timer = undefined;
    pending = [];
  };
  return push;
}

/** Time a burst of library, highlight or Hardcover events is gathered in before the next refresh. */
export const BURST_MS = 250;

/**
 * The same for the home widgets after Hardcover events. A sync run sends one
 * event per book, often further apart than BURST_MS, and each refresh loads
 * every widget on screen again.
 */
export const HOME_BURST_MS = 2000;

export function startEventStream(qc: QueryClient): () => void {
  const conn = useConnection.getState();
  let es: EventSource | null = null;
  let retry: number | undefined;
  let closed = false;
  // Safari drops the stream without any error when a tab sleeps, the Mac
  // sleeps or a page comes back from the back/forward cache. The server sends
  // a `ping` every 20 s, so a stream silent for longer than STALE_MS is dead.
  const STALE_MS = 50_000;
  let lastSeen = Date.now();
  let lastId = 0;

  const libraryChanged = throttled<LibraryEvent>(BURST_MS, (batch) => {
    // Being read further changes neither a book's file nor its details, and an
    // open reader reports it every few seconds: its book and the highlights
    // (which the server looks up in the text) stay as they are. An open reader
    // needs them again only for its own book.
    const changed = batch.filter((ev) => !ev.reading);
    const predicate = ({ queryKey: k }: { queryKey: QueryKey }) =>
      k[1] !== "reader" || changed.some((ev) => ev.bookIds.length === 0 || ev.bookIds.includes(k[2] as number));
    qc.invalidateQueries({ queryKey: keys.books, predicate });
    if (batch.some((ev) => ev.action === "removed")) qc.invalidateQueries({ queryKey: keys.review }); // deleted books lose review items
    qc.invalidateQueries({ queryKey: keys.kobo }); // KEPUB counts
    if (changed.length) qc.invalidateQueries({ queryKey: keys.highlights, predicate }); // titles, covers, deleted books
  });
  // Highlights changed for these books (none = any book): the lists, the
  // count on those books' pages, which lives with the book's figures (BS-53),
  // and how many web highlights wait for the Kobo.
  const highlightsChanged = throttled<readonly number[]>(BURST_MS, (batch) => {
    qc.invalidateQueries({ queryKey: keys.highlights });
    qc.invalidateQueries({ queryKey: keys.kobo, exact: true });
    const ids = batch.some((b) => b.length === 0) ? [] : [...new Set(batch.flat())];
    refreshBookPages(qc, ids, keys.bookStats);
  });
  const homeChanged = throttled<undefined>(HOME_BURST_MS, () => {
    qc.invalidateQueries({ queryKey: ["books", "home"] }); // lists, and stats from the Hardcover journal (feat/widget-home)
  });
  // Hardcover cache changed (matches, lists, statuses): refetch what is shown, but not searches.
  const hardcoverChanged = throttled<HardcoverEvent>(BURST_MS, (batch) => {
    qc.invalidateQueries({ queryKey: keys.hardcover, predicate: (q) => q.queryKey[1] !== "search" });
    if (batch.some((ev) => ev.what === "matches")) qc.invalidateQueries({ queryKey: keys.review });
    // The sync preview compares every book: not again after each book a
    // run compared, only once the run ends (an event without books).
    if (batch.some((ev) => !(ev.what === "sync" && ev.bookIds?.length))) qc.invalidateQueries({ queryKey: keys.hcSyncPreview });
    // Shelves and book lists can follow a Hardcover list.
    if (batch.some((ev) => ev.what === "lists")) for (const k of ["list", "counts", "shelves"]) qc.invalidateQueries({ queryKey: ["books", k] });
    // The book page shows Hardcover's review and pages; no library event follows a Hardcover-only change (BS-53).
    const pages = batch.filter((ev) => HC_BOOK_PAGE.has(ev.what)).map((ev) => ev.bookIds ?? []);
    if (pages.length) {
      const ids = pages.some((b) => b.length === 0) ? [] : [...new Set(pages.flat())];
      refreshBookPages(qc, ids, keys.bookStats);
      refreshBookPages(qc, ids, keys.ownReview);
    }
  });
  const seen = (e: Event) => {
    lastSeen = Date.now();
    const id = Number((e as MessageEvent).lastEventId);
    if (id > lastId) lastId = id;
  };

  const parse = <T,>(e: MessageEvent): T => {
    seen(e);
    return JSON.parse(e.data) as T;
  };

  /** Drops the current stream and opens a new one that picks up after lastId. */
  const reopen = () => {
    if (closed) return;
    window.clearTimeout(retry);
    es?.close();
    conn.set({ link: "connecting" });
    open();
  };

  const open = () => {
    lastSeen = Date.now();
    es = new EventSource(`${API_ORIGIN}/api/events${lastId ? `?lastEventId=${lastId}` : ""}`);
    es.addEventListener("ping", seen);
    es.addEventListener("hello", (e) => {
      const h = parse<HelloEvent>(e as MessageEvent);
      const wasOffline = useConnection.getState().link !== "live";
      conn.set({ link: "live", serverVersion: h.version });
      // After an outage, refresh what is on screen (cheap, cached data stays visible).
      if (wasOffline) qc.invalidateQueries();
    });
    es.addEventListener("job", (e) => {
      const job = parse<JobEvent>(e as MessageEvent).job;
      upsertJob(qc, job);
      patchJobTasks(qc, job);
    });
    // Books changed. The books prefix holds every book query (lists, shelves,
    // home, search, each book's detail and page), so no per-book pass is needed.
    es.addEventListener("library", (e) => {
      libraryChanged(parse<LibraryEvent>(e as MessageEvent));
    });
    es.addEventListener("prefs", (e) => {
      qc.invalidateQueries({ queryKey: keys.pref(parse<PrefsEvent>(e as MessageEvent).key) });
    });
    es.addEventListener("review", () => qc.invalidateQueries({ queryKey: keys.review }));
    es.addEventListener("hardcover", (e) => {
      hardcoverChanged(parse<HardcoverEvent>(e as MessageEvent));
      homeChanged(undefined);
    });
    es.addEventListener("kobo", () => qc.invalidateQueries({ queryKey: keys.kobo }));
    es.addEventListener("highlights", (e) => highlightsChanged(parse<HighlightsEvent>(e as MessageEvent).bookIds ?? []));
    // A book's place changed (web reader or Kobo): an open reader asks again.
    es.addEventListener("place", (e) => qc.invalidateQueries({ queryKey: keys.readerPlace(parse<PlaceEvent>(e as MessageEvent).bookId) }));
    // Shelves changed (feat/shelves): shelf data and shelf book lists live under "books".
    es.addEventListener("shelves", () => qc.invalidateQueries({ queryKey: keys.books }));
    // New log lines (at most one event a second): refetch the log if it is on screen.
    es.addEventListener("log", () => {
      qc.invalidateQueries({ queryKey: [...keys.logs, "list"] });
      qc.invalidateQueries({ queryKey: keys.koboActivity }); // its mini log (only refetched while shown)
    });
    es.addEventListener("resync", () => qc.invalidateQueries());
    es.onerror = () => {
      conn.set({ link: "offline" });
      // The browser retries on its own while the connection is in CONNECTING;
      // if it gave up (CLOSED), start over after a pause.
      if (es?.readyState === EventSource.CLOSED && !closed) {
        es.close();
        retry = window.setTimeout(open, 3000);
      }
    };
  };
  open();

  // A stream is checked when the page wakes up and on a slow timer; timers
  // in background tabs are throttled, the wake-up events catch that case.
  const check = () => {
    if (closed || document.visibilityState === "hidden") return;
    if (es?.readyState === EventSource.CLOSED || Date.now() - lastSeen > STALE_MS) reopen();
  };
  const onPageShow = (e: PageTransitionEvent) => (e.persisted ? reopen() : check());
  const watchdog = window.setInterval(check, 15_000);
  document.addEventListener("visibilitychange", check);
  window.addEventListener("pageshow", onPageShow);
  window.addEventListener("online", reopen);
  window.addEventListener("focus", check);

  return () => {
    closed = true;
    libraryChanged.cancel();
    highlightsChanged.cancel();
    hardcoverChanged.cancel();
    homeChanged.cancel();
    window.clearTimeout(retry);
    window.clearInterval(watchdog);
    document.removeEventListener("visibilitychange", check);
    window.removeEventListener("pageshow", onPageShow);
    window.removeEventListener("online", reopen);
    window.removeEventListener("focus", check);
    es?.close();
  };
}
