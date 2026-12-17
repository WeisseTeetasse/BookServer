import { useState } from "react";
import { Link } from "react-router";
import { useJobs } from "../api/hooks";
import { JobRow } from "./JobRow";

/** Floating tray with live background work. Only visible while something runs or when opened. */
export function JobTray() {
  const { data } = useJobs();
  const [open, setOpen] = useState(false);
  const jobs = data?.items ?? [];
  const active = jobs.filter((j) => j.status === "queued" || j.status === "running");
  const recent = jobs.filter((j) => !active.includes(j)).slice(0, 5);
  if (!open && active.length === 0) return null;

  const overall = active.length ? active.reduce((s, j) => s + j.progress, 0) / active.length : 1;
  return (
    <aside className={`tray ${open ? "tray-open" : ""}`}>
      {open && (
        <div className="tray-panel">
          <div className="tray-head">
            <strong>Activity</strong>
            <Link to="/settings/activity" onClick={() => setOpen(false)}>Show all</Link>
          </div>
          {active.length === 0 && <p className="muted small">Nothing running.</p>}
          {active.map((j) => <JobRow key={j.id} job={j} compact />)}
          {recent.length > 0 && <div className="tray-sub">Recently</div>}
          {recent.map((j) => <JobRow key={j.id} job={j} compact />)}
        </div>
      )}
      <button className="tray-pill" onClick={() => setOpen(!open)} aria-expanded={open}>
        <Ring value={overall} spinning={active.length > 0} />
        {active.length > 0 ? `${active.length} running` : "Activity"}
      </button>
    </aside>
  );
}

function Ring({ value, spinning }: { value: number; spinning: boolean }) {
  const c = 2 * Math.PI * 8;
  return (
    <svg width="20" height="20" viewBox="0 0 20 20" className={spinning ? "ring-live" : ""}>
      <circle cx="10" cy="10" r="8" fill="none" stroke="currentColor" strokeOpacity=".18" strokeWidth="2.5" />
      <circle
        cx="10" cy="10" r="8" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round"
        strokeDasharray={c} strokeDashoffset={c * (1 - value)} transform="rotate(-90 10 10)"
        style={{ transition: "stroke-dashoffset .25s ease" }}
      />
    </svg>
  );
}
