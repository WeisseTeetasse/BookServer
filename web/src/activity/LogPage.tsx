// The server log: what BookServer did and what went wrong, newest first,
// following along live. Filtering happens on the server (GET /api/logs).
import { useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useLogSettings, useLogs, useSetLogLevel, type LogEntry, type LogLevel } from "../api/logs";
import { HardcoverDuplicates } from "./HardcoverDuplicates";
import { Icon } from "../components/Icon";
import { copyText } from "../components/clipboard";
import "../settings/settings.css"; // .seg, .btn-quiet
import "./activity.css";

const SHOW: { level: LogLevel; label: string }[] = [
  { level: "error", label: "Errors" },
  { level: "warn", label: "Problems" },
  { level: "info", label: "Everything" },
  { level: "debug", label: "With details" },
];

const RECORD: { level: LogLevel; label: string }[] = [
  { level: "error", label: "Errors" },
  { level: "warn", label: "Problems" },
  { level: "info", label: "Normal" },
  { level: "debug", label: "Detailed" },
];

export function LogPage() {
  const [params, setParams] = useSearchParams();
  const level = (params.get("level") as LogLevel | null) ?? "info";
  const areas = params.get("area")?.split(",").filter(Boolean) ?? [];
  const bookId = Number(params.get("book")) || undefined;
  const jobId = Number(params.get("job")) || undefined;
  const [text, setText] = useState(params.get("q") ?? "");
  const q = params.get("q") ?? "";

  const set = (patch: Record<string, string | undefined>) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p);
        for (const [k, v] of Object.entries(patch)) {
          if (v) n.set(k, v);
          else n.delete(k);
        }
        return n;
      },
      { replace: true },
    );

  useEffect(() => {
    if (text.trim() === q) return;
    const t = window.setTimeout(() => set({ q: text.trim() || undefined }), 200);
    return () => window.clearTimeout(t);
  }, [text]);

  const logs = useLogs({ level, areas, q, bookId, jobId });
  const settings = useLogSettings();
  const setLevel = useSetLogLevel();
  const allAreas = logs.data?.pages[0]?.areas ?? [];
  const areaLabel = useMemo(() => new Map(allAreas.map((a) => [a.id, a.label])), [allAreas]);
  const items = useMemo(() => logs.data?.pages.flatMap((p) => p.items) ?? [], [logs.data]);
  const days = useMemo(() => groupByDay(items), [items]);

  const toggleArea = (id: string) => {
    const next = areas.includes(id) ? areas.filter((a) => a !== id) : [...areas, id];
    set({ area: next.join(",") || undefined });
  };

  return (
    <div className="act log-page">
      <header className="act-head">
        <h1>Activity</h1>
        <span className="grow" />
        <label className="act-search">
          <Icon name="search" size={17} />
          <input
            type="search"
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => e.key === "Escape" && setText("")}
            placeholder="Search the log, or a code like IMP-110"
            aria-label="Search the log"
          />
        </label>
      </header>
      <HardcoverDuplicates />

      <div className="log-filters">
        <div className="seg" role="group" aria-label="Show">
          {SHOW.map((s) => (
            <button key={s.level} className={level === s.level ? "on" : ""} onClick={() => set({ level: s.level === "info" ? undefined : s.level })}>
              {s.label}
            </button>
          ))}
        </div>
        <div className="log-areas" role="group" aria-label="Areas">
          {allAreas.map((a) => (
            <button key={a.id} className={`chip ${areas.includes(a.id) ? "on" : ""}`} onClick={() => toggleArea(a.id)}>
              {a.label}
            </button>
          ))}
          {areas.length > 0 && (
            <button className="chip chip-clear" onClick={() => set({ area: undefined })}>
              All areas
            </button>
          )}
        </div>
        {bookId && (
          <button className="chip on" onClick={() => set({ book: undefined })} title="Show all books">
            Book {bookId} <Icon name="x" size={12} />
          </button>
        )}
        {jobId && (
          <button className="chip on" onClick={() => set({ job: undefined })} title="Show every job">
            Job {jobId} <Icon name="x" size={12} />
          </button>
        )}
      </div>

      <section className="log-list" aria-live="off">
        {logs.isPending && <p className="muted">Loading the log…</p>}
        {logs.isError && <p className="error">Could not load the log: {logs.error.message}</p>}
        {!logs.isPending && items.length === 0 && (
          <p className="empty">Nothing in the log{q || areas.length || level !== "info" || bookId || jobId ? " for these filters" : " yet"}.</p>
        )}
        {days.map(([day, entries]) => (
          <div key={day} className="log-day">
            <h2 className="log-day-head">{dayLabel(day)}</h2>
            {entries.map((e) => (
              <LogRow key={e.id} e={e} area={areaLabel.get(e.area) ?? e.area} />
            ))}
          </div>
        ))}
        {logs.hasNextPage && (
          <button className="btn btn-quiet log-more" disabled={logs.isFetchingNextPage} onClick={() => logs.fetchNextPage()}>
            {logs.isFetchingNextPage ? "Loading…" : "Show older entries"}
          </button>
        )}
      </section>

      <footer className="log-record" id="setting-logs.level">
        <div>
          <strong>What the server records</strong>
          <p className="muted">
            Kept for {settings.data?.keepDays ?? 14} days, and also in the system journal on the server.
            {settings.data?.forcedDebug && " The server was started in debug mode, so it records everything until its next restart."}
          </p>
        </div>
        <div className="seg" role="group" aria-label="Recording level">
          {RECORD.map((r) => (
            <button
              key={r.level}
              className={settings.data?.level === r.level ? "on" : ""}
              onClick={() => setLevel.mutate(r.level)}
              disabled={!settings.data}
            >
              {r.label}
            </button>
          ))}
        </div>
      </footer>
    </div>
  );
}

function LogRow({ e, area }: { e: LogEntry; area: string }) {
  const [open, setOpen] = useState(false);
  const [copied, setCopied] = useState<"" | "ok" | "failed">("");
  const details = Object.entries(e.details);
  const copy = async () => {
    setCopied((await copyText(lineText(e))) ? "ok" : "failed");
    window.setTimeout(() => setCopied(""), 1500);
  };
  return (
    <div className={`log-row lvl-${e.level} ${open ? "open" : ""}`}>
      <button className="log-main" onClick={() => setOpen(!open)} aria-expanded={open}>
        <time dateTime={e.at} title={new Date(e.at).toLocaleString()}>
          {new Date(e.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}
        </time>
        <span className="log-lvl">{levelWord(e.level)}</span>
        <span className="log-area">{area}</span>
        <span className="log-msg">{e.message}</span>
        {e.code && <code className="log-code">{e.code}</code>}
      </button>
      {open && (
        <div className="log-more-info">
          <dl>
            {e.bookId && (
              <>
                <dt>Book</dt>
                <dd>
                  <Link to={`/books/${e.bookId}`}>Open book {e.bookId}</Link> ·{" "}
                  <Link to={`/settings/activity?book=${e.bookId}`}>Everything about this book</Link>
                </dd>
              </>
            )}
            {e.jobId && (
              <>
                <dt>Job</dt>
                <dd>{e.jobId}</dd>
              </>
            )}
            {details.map(([k, v]) => (
              <FragmentRow key={k} k={k} v={v} />
            ))}
            <dt>Time</dt>
            <dd>{new Date(e.at).toLocaleString()}</dd>
          </dl>
          <button className="btn btn-quiet btn-small" onClick={copy}>
            {copied === "ok" ? "Copied" : copied === "failed" ? "Copy failed" : "Copy this line"}
          </button>
        </div>
      )}
    </div>
  );
}

function FragmentRow({ k, v }: { k: string; v: string }) {
  return (
    <>
      <dt>{k}</dt>
      <dd className={v.includes("\n") ? "pre" : ""}>{v}</dd>
    </>
  );
}

function levelWord(l: LogLevel) {
  return { error: "Error", warn: "Problem", info: "", debug: "Detail" }[l];
}

/** The line as journald shows it, to paste into a bug report. */
function lineText(e: LogEntry) {
  const trace = [e.code, e.bookId && `book=${e.bookId}`, e.jobId && `job=${e.jobId}`, ...Object.entries(e.details).map(([k, v]) => `${k}=${JSON.stringify(v)}`)]
    .filter(Boolean)
    .join(" ");
  return `${e.at} ${e.level.toUpperCase()} ${e.message}${trace ? ` [${trace}]` : ""}`;
}

function groupByDay(items: LogEntry[]): [string, LogEntry[]][] {
  const out: [string, LogEntry[]][] = [];
  for (const e of items) {
    const d = new Date(e.at);
    const day = `${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}`;
    if (out.length === 0 || out[out.length - 1][0] !== day) out.push([day, []]);
    out[out.length - 1][1].push(e);
  }
  return out;
}

function dayLabel(day: string) {
  const [y, m, d] = day.split("-").map(Number);
  const date = new Date(y, m - 1, d);
  const today = new Date();
  const diff = Math.round((new Date(today.getFullYear(), today.getMonth(), today.getDate()).getTime() - date.getTime()) / 86400000);
  if (diff === 0) return "Today";
  if (diff === 1) return "Yesterday";
  return date.toLocaleDateString([], { weekday: "long", day: "numeric", month: "long" });
}
