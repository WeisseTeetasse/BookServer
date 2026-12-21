// Settings > Jobs: every kind of background work once (GET /jobs/tasks; the
// server groups the runs). Scheduled tasks show their last and next run and
// how the last one went; a click opens the details of the last run. Every
// single run stays in the log.
import { useState } from "react";
import { Link } from "react-router";
import type { Job, JobTask } from "../api/client";
import { useCreateJob, useCancelJob, useJobTasks, useRunningJobs } from "../api/hooks";
import { Icon } from "../components/Icon";
import { ProgressBar } from "../components/Progress";
import { ago, duration, until } from "./time";
import "../activity/activity.css";

export function JobsPage() {
  const { data, isPending, isError, error } = useJobTasks();
  const { data: running } = useRunningJobs();
  const tasks = data ?? [];
  const scheduled = tasks.filter((t) => t.recurring);
  const other = tasks.filter((t) => !t.recurring);
  // Rows never move (owner, 2026-12-18): a running task is shaded where it
  // is, with what each of its runs is doing.
  const runsOf = (t: JobTask) => (running ?? []).filter((j) => j.kind === t.kind);
  const waiting = tasks.reduce((n, t) => n + t.waiting, 0);
  const busy = running?.length ?? tasks.reduce((n, t) => n + t.running, 0);
  return (
    <div className="act jobs-page">
      <header className="act-head">
        <h1>Jobs</h1>
        {!isPending && (
          <p className="muted jobs-busy" aria-live="polite">
            {busy === 0 ? "Nothing is running" : `${busy} ${busy === 1 ? "worker" : "workers"} busy`}
            {waiting > 0 && ` · ${waiting} waiting`}
          </p>
        )}
      </header>
      {isError && <p className="error">Could not load the jobs: {error.message}</p>}
      {isPending && <div className="tasks tasks-loading" />}
      {scheduled.length > 0 && <TaskGroup title="Scheduled" hint="Run by themselves" tasks={scheduled} runsOf={runsOf} />}
      {other.length > 0 && <TaskGroup title="When needed" hint="Run after uploads, changes or a click" tasks={other} runsOf={runsOf} />}
      {!isPending && tasks.length === 0 && <p className="muted">No background work yet.</p>}
      <p className="muted small tasks-foot">
        Each task is shown once with its latest run. Every single run is in the <Link to="/settings/activity?area=jobs">log</Link>.
      </p>
    </div>
  );
}

function TaskGroup({ title, hint, tasks, runsOf }: { title: string; hint: string; tasks: JobTask[]; runsOf: (t: JobTask) => Job[] }) {
  return (
    <section className="tasks-group" aria-label={title}>
      <h2 className="tasks-title">
        {title} <span>{hint}</span>
      </h2>
      <div className="tasks">
        {tasks.map((t) => (
          <TaskRow key={t.key} t={t} runs={runsOf(t)} />
        ))}
      </div>
    </section>
  );
}

type Tone = "running" | "ok" | "failed" | "canceled" | "never";

function toneOf(t: JobTask): Tone {
  if (t.active) return "running";
  if (!t.lastRun) return "never";
  return t.lastRun.status === "done" ? "ok" : t.lastRun.status === "failed" ? "failed" : "canceled";
}

/** Why a queued task has not started: another task it never runs beside, or no free worker. */
const waitText = (t: JobTask) => (t.waitingFor ? `Starts after “${t.waitingFor}”` : "Waiting for a free worker");

function TaskRow({ t, runs }: { t: JobTask; runs: Job[] }) {
  const [open, setOpen] = useState(false);
  const cancel = useCancelJob();
  const start = useCreateJob();
  const tone = runs.length > 0 ? "running" : toneOf(t);
  const last = t.lastRun;
  const lastText = last
    ? `${last.status === "done" ? "Worked" : last.status === "failed" ? "Failed" : "Cancelled"} ${ago(last.finishedAt ?? last.createdAt)}`
    : "Not run yet";
  const nextText = t.active
    ? t.active.status === "queued"
      ? `${t.waiting} waiting`
      : `${runs.length > 0 ? `${Math.round(runs[0].progress * 100)} % · ` : ""}${t.running > 1 ? `${t.running} running` : "Running now"}${t.waiting ? ` · ${t.waiting} waiting` : ""}`
    : t.paused
      ? `Paused: ${t.paused}`
      : t.nextRunAt
        ? `Next ${until(t.nextRunAt)}`
        : t.recurring
          ? ""
          : "When needed";
  return (
    <div className={`task tone-${tone} ${runs.length > 0 ? "busy" : ""} ${open ? "open" : ""}`}>
      <button type="button" className="task-main" onClick={() => setOpen(!open)} aria-expanded={open}>
        <span className="task-ic" aria-label={TONE_LABEL[tone]} title={TONE_LABEL[tone]}>
          {tone === "running" ? (
            <span className="spin" />
          ) : (
            <Icon name={tone === "ok" ? "check" : tone === "never" ? "calendar" : "x"} size={15} stroke={2.4} />
          )}
        </span>
        <span className="task-name">
          <b>{t.title}</b>
          <small>
            {runs.length > 0
              ? `${runs[0].message || "Working"}${runs.length > 1 ? ` (and ${runs.length - 1} more)` : ""}`
              : t.active?.status === "queued"
                ? waitText(t)
                : `${t.every ? `${cap(t.every)} · ` : ""}${t.description}`}
          </small>
        </span>
        <span className="task-when">
          <span className={`task-last ${tone === "failed" ? "bad" : ""}`}>{lastText}</span>
          {nextText && <span className="task-next">{nextText}</span>}
        </span>
        <History t={t} />
        <Icon name="right" size={15} className="task-chev" />
      </button>
      {runs.length > 0 && (
        // Laid over the row's bottom edge: a running row is as tall as an idle one.
        <div className="task-bar" aria-hidden="true">
          <ProgressBar value={runs[0].progress} />
        </div>
      )}
      {t.kind === "editionScan" && (
        <button type="button" className="btn-soft" disabled={!!t.active || start.isPending}
          onClick={() => start.mutate({ kind: t.kind })}>Check for other editions</button>
      )}
      {open && <TaskDetails t={t} runs={runs} onCancel={(id) => cancel.mutate(id)} />}
    </div>
  );
}

const TONE_LABEL: Record<Tone, string> = {
  running: "Running",
  ok: "Last run worked",
  failed: "Last run failed",
  canceled: "Last run was cancelled",
  never: "Not run yet",
};

/** The latest runs as dots, oldest on the left. */
function History({ t }: { t: JobTask }) {
  const runs = [...t.recent].reverse();
  return (
    <span className="task-hist" aria-label={`${t.runs} runs in the last 7 days, ${t.failedRuns} failed`} title={`${t.runs} runs in the last 7 days${t.failedRuns ? `, ${t.failedRuns} failed` : ""}`}>
      {runs.map((r) => (
        <i key={r.id} className={`h-${r.status}`} />
      ))}
    </span>
  );
}

function TaskDetails({ t, runs, onCancel }: { t: JobTask; runs: Job[]; onCancel: (id: number) => void }) {
  const j: Job | undefined = t.lastRun;
  const rows: [string, React.ReactNode][] = [];
  if (j) {
    rows.push(["Last run", `${fmt(j.startedAt ?? j.createdAt)}${j.title && j.title !== t.title ? ` · ${j.title}` : ""}`]);
    const d = duration(j.startedAt, j.finishedAt);
    if (d) rows.push(["Took", d]);
    rows.push(["Result", j.status === "done" ? "Worked" : j.status === "failed" ? "Failed" : "Cancelled"]);
    if (j.error) rows.push(["Error", <span className="error">{j.error}</span>]);
    if (j.message) rows.push(["Last step", j.message]);
    for (const [k, v] of Object.entries(j.result ?? {})) rows.push([label(k), show(v)]);
  }
  if (t.lastSuccessAt && j?.status !== "done") rows.push(["Last worked", fmt(t.lastSuccessAt)]);
  if (t.nextRunAt && !t.paused) rows.push(["Next run", `${fmt(t.nextRunAt)} (${until(t.nextRunAt)})`]);
  if (t.paused) rows.push(["Paused", t.paused]);
  rows.push(["Last 7 days", `${t.runs} ${t.runs === 1 ? "run" : "runs"}${t.failedRuns ? `, ${t.failedRuns} failed` : ""}`]);
  return (
    <div className="task-details">
      {(runs.length > 0 || t.active?.status === "queued") && (
        <div className="task-runs">
          {runs.map((j) => (
            <div className="task-run" key={j.id}>
              <span>
                {j.title && j.title !== t.title ? `${j.title}: ` : ""}
                {j.message || "Working"} · {Math.round(j.progress * 100)} %
              </span>
              <button className="link-btn" onClick={() => onCancel(j.id)}>
                Cancel
              </button>
            </div>
          ))}
          {runs.length === 0 && t.active && (
            <div className="task-run">
              <span>{t.active.title || waitText(t)}</span>
              <button className="link-btn" onClick={() => onCancel(t.active!.id)}>
                Cancel
              </button>
            </div>
          )}
        </div>
      )}
      <dl>
        {rows.map(([k, v]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{v}</dd>
          </div>
        ))}
      </dl>
      {j && (
        <Link className="lnk small" to={`/settings/activity?job=${j.id}&level=debug`}>
          This run in the log
        </Link>
      )}
    </div>
  );
}

const fmt = (iso: string) => new Date(iso).toLocaleString(undefined, { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
/** "booksChanged" -> "Books changed" */
const label = (k: string) => cap(k.replace(/([a-z])([A-Z])/g, "$1 $2").toLowerCase());
function show(v: unknown): string {
  if (Array.isArray(v)) return v.length <= 5 && v.every((x) => typeof x !== "object") ? v.join(", ") || "none" : `${v.length}`;
  if (v && typeof v === "object") return JSON.stringify(v);
  if (typeof v === "boolean") return v ? "yes" : "no";
  return String(v);
}
