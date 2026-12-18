// Settings > Jobs: every kind of background work once (GET /jobs/tasks; the
// server groups the runs). Scheduled tasks show their last and next run and
// how the last one went; a click opens the details of the last run. Every
// single run stays in the log.
import { useState } from "react";
import { Link } from "react-router";
import type { Job, JobTask } from "../api/client";
import { useCancelJob, useJobTasks, useRunningJobs } from "../api/hooks";
import { Icon } from "../components/Icon";
import { ProgressBar } from "../components/Progress";
import { ago, duration, until } from "./time";
import "../activity/activity.css";

export function JobsPage() {
  const { data, isPending, isError, error } = useJobTasks();
  const tasks = data ?? [];
  const scheduled = tasks.filter((t) => t.recurring);
  const other = tasks.filter((t) => !t.recurring);
  return (
    <div className="act jobs-page">
      <header className="act-head">
        <h1>Jobs</h1>
      </header>
      {isError && <p className="error">Could not load the jobs: {error.message}</p>}
      {isPending && <div className="tasks tasks-loading" />}
      {!isPending && <RunningNow tasks={tasks} />}
      {scheduled.length > 0 && <TaskGroup title="Scheduled" hint="Run by themselves" tasks={scheduled} />}
      {other.length > 0 && <TaskGroup title="When needed" hint="Run after uploads, changes or a click" tasks={other} />}
      {!isPending && tasks.length === 0 && <p className="muted">No background work yet.</p>}
      <p className="muted small tasks-foot">
        Each task is shown once with its latest run. Every single run is in the <Link to="/settings/activity?area=jobs">log</Link>.
      </p>
    </div>
  );
}

/** What the workers are doing now: one row per running run, with the
 *  book it is on (the run's message) and its progress. */
function RunningNow({ tasks }: { tasks: JobTask[] }) {
  const { data: running } = useRunningJobs();
  const cancel = useCancelJob();
  const waiting = tasks.reduce((n, t) => n + t.waiting, 0);
  if (!running) return null;
  return (
    <section className="tasks-group running-now" aria-label="Running now">
      <h2 className="tasks-title">
        Running now{" "}
        <span>
          {running.length === 0 ? "Nothing is running" : `${running.length} ${running.length === 1 ? "worker" : "workers"} busy`}
          {waiting > 0 && ` · ${waiting} waiting`}
        </span>
      </h2>
      {running.length > 0 && (
        <div className="tasks">
          {running.map((j) => (
            <div className="task tone-running worker" key={j.id}>
              <div className="task-main">
                <span className="task-ic" aria-hidden="true">
                  <span className="spin" />
                </span>
                <span className="task-name">
                  <b>{j.title || j.kind}</b>
                  <small>{j.message || "Starting"}</small>
                </span>
                <span className="task-when">
                  <span className="task-last">{Math.round(j.progress * 100)} %</span>
                  {j.startedAt && <span className="task-next">Started {ago(j.startedAt)}</span>}
                </span>
                <button className="link-btn" onClick={() => cancel.mutate(j.id)}>
                  Cancel
                </button>
              </div>
              <div className="task-live">
                <ProgressBar value={j.progress} />
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

function TaskGroup({ title, hint, tasks }: { title: string; hint: string; tasks: JobTask[] }) {
  return (
    <section className="tasks-group">
      <h2 className="tasks-title">
        {title} <span>{hint}</span>
      </h2>
      <div className="tasks">
        {tasks.map((t) => (
          <TaskRow key={t.key} t={t} />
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

function TaskRow({ t }: { t: JobTask }) {
  const [open, setOpen] = useState(false);
  const cancel = useCancelJob();
  const tone = toneOf(t);
  const last = t.lastRun;
  const lastText = last
    ? `${last.status === "done" ? "Worked" : last.status === "failed" ? "Failed" : "Cancelled"} ${ago(last.finishedAt ?? last.createdAt)}`
    : "Not run yet";
  const nextText = t.active
    ? t.active.status === "queued"
      ? `${t.waiting} waiting for a free worker`
      : `${t.running > 1 ? `${t.running} running` : "Running now"}${t.waiting ? ` · ${t.waiting} waiting` : ""}`
    : t.paused
      ? `Paused: ${t.paused}`
      : t.nextRunAt
        ? `Next ${until(t.nextRunAt)}`
        : t.recurring
          ? ""
          : "When needed";
  return (
    <div className={`task tone-${tone} ${open ? "open" : ""}`}>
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
          <small>{t.every ? `${cap(t.every)} · ` : ""}{t.description}</small>
        </span>
        <span className="task-when">
          <span className={`task-last ${tone === "failed" ? "bad" : ""}`}>{lastText}</span>
          {nextText && <span className="task-next">{nextText}</span>}
        </span>
        <History t={t} />
        <Icon name="right" size={15} className="task-chev" />
      </button>
      {t.active && (
        <div className="task-live">
          <ProgressBar value={t.active.progress} />
          <div className="job-msg">
            <span>{t.active.title && t.active.title !== t.title ? `${t.active.title}: ` : ""}{t.active.message || (t.active.status === "queued" ? "Waiting for a free worker" : "Working")}
              {t.running > 1 && ` (and ${t.running - 1} more)`}</span>
            <span>
              {Math.round(t.active.progress * 100)} %{" "}
              <button className="link-btn" onClick={() => cancel.mutate(t.active!.id)}>
                Cancel
              </button>
            </span>
          </div>
        </div>
      )}
      {open && <TaskDetails t={t} />}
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

function TaskDetails({ t }: { t: JobTask }) {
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
