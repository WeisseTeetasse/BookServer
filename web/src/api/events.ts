// Keeps the query cache in step with the server through GET /api/events.
// Components never subscribe to events themselves; they read queries, and
// this module patches or invalidates those queries as events arrive.
import type { QueryClient } from "@tanstack/react-query";
import { API_ORIGIN, type HelloEvent, type Job, type JobEvent, type LibraryEvent, type PrefsEvent } from "./client";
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

export function startEventStream(qc: QueryClient): () => void {
  const conn = useConnection.getState();
  let es: EventSource | null = null;
  let retry: number | undefined;
  let closed = false;

  const parse = <T,>(e: MessageEvent): T => JSON.parse(e.data) as T;

  const open = () => {
    es = new EventSource(`${API_ORIGIN}/api/events`);
    es.addEventListener("hello", (e) => {
      const h = parse<HelloEvent>(e as MessageEvent);
      const wasOffline = useConnection.getState().link !== "live";
      conn.set({ link: "live", serverVersion: h.version });
      // After an outage, refresh what is on screen (cheap, cached data stays visible).
      if (wasOffline) qc.invalidateQueries();
    });
    es.addEventListener("job", (e) => upsertJob(qc, parse<JobEvent>(e as MessageEvent).job));
    es.addEventListener("library", (e) => {
      const ev = parse<LibraryEvent>(e as MessageEvent);
      qc.invalidateQueries({ queryKey: keys.books });
      qc.invalidateQueries({ queryKey: keys.kobo }); // KEPUB counts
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
    // Shelves changed (feat/shelves): shelf data and shelf book lists live under "books".
    es.addEventListener("shelves", () => qc.invalidateQueries({ queryKey: keys.books }));
    // New log lines (at most one event a second): refetch the log if it is on screen.
    es.addEventListener("log", () => qc.invalidateQueries({ queryKey: [...keys.logs, "list"] }));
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

  return () => {
    closed = true;
    window.clearTimeout(retry);
    es?.close();
  };
}
