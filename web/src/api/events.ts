// Keeps the query cache in step with the server through GET /api/events.
// Components never subscribe to events themselves; they read queries, and
// this module patches or invalidates those queries as events arrive.
import type { QueryClient } from "@tanstack/react-query";
import { API_ORIGIN, type HelloEvent, type Job, type JobEvent, type JobTask, type LibraryEvent, type PrefsEvent } from "./client";
import { keys } from "./keys";
import { useConnection } from "../state/connection";

export function upsertJob(qc: QueryClient, job: Job) {
  qc.setQueryData<{ items: Job[] }>(keys.jobs, (old) => {
    if (!old) return old; // not loaded yet; the first fetch will include it
    const i = old.items.findIndex((j) => j.id === job.id);
    const items = i >= 0 ? old.items.with(i, job) : [job, ...old.items];
    return { items: items.sort((a, b) => b.id - a.id) };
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
    if (running && r >= 0) qc.setQueryData<Job[]>(keys.runningJobs, running.with(r, job));
    if (items && i >= 0) qc.setQueryData<JobTask[]>(keys.jobTasks, items.with(i, { ...items[i], active: job }));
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
    es.addEventListener("library", (e) => {
      const ev = parse<LibraryEvent>(e as MessageEvent);
      qc.invalidateQueries({ queryKey: keys.books });
      qc.invalidateQueries({ queryKey: keys.kobo }); // KEPUB counts
      qc.invalidateQueries({ queryKey: keys.highlights }); // titles, covers, deleted books
      ev.bookIds.forEach((id) => qc.invalidateQueries({ queryKey: keys.book(id) }));
    });
    es.addEventListener("prefs", (e) => {
      qc.invalidateQueries({ queryKey: keys.pref(parse<PrefsEvent>(e as MessageEvent).key) });
    });
    es.addEventListener("review", () => qc.invalidateQueries({ queryKey: keys.review }));
    // Hardcover cache changed (matches, lists, statuses): refetch what is shown, but not searches.
    es.addEventListener("hardcover", () => {
      qc.invalidateQueries({ queryKey: keys.hardcover, predicate: (q) => q.queryKey[1] !== "search" });
      qc.invalidateQueries({ queryKey: ["books", "home"] }); // stats read the Hardcover journal (feat/widget-home)
    });
    es.addEventListener("kobo", () => qc.invalidateQueries({ queryKey: keys.kobo }));
    es.addEventListener("highlights", (e) => {
      seen(e);
      qc.invalidateQueries({ queryKey: keys.highlights });
    });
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
    window.clearTimeout(retry);
    window.clearInterval(watchdog);
    document.removeEventListener("visibilitychange", check);
    window.removeEventListener("pageshow", onPageShow);
    window.removeEventListener("online", reopen);
    window.removeEventListener("focus", check);
    es?.close();
  };
}
