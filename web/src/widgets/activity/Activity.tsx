import type { CSSProperties } from "react";
import type { Job } from "../../api/client";
import { useJobs } from "../../api/hooks";
import { Icon } from "../../components/Icon";
import { defineWidget, type WidgetProps } from "../types";
import { MoreLink, WidgetEmpty, WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";

const isActive = (j: Job) => j.status === "queued" || j.status === "running";

function ago(iso?: string) {
  if (!iso) return "";
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString();
}

function JobLine({ job }: { job: Job }) {
  const active = isActive(job);
  const sub =
    job.status === "failed"
      ? job.error || "Failed"
      : active
        ? job.message || (job.status === "queued" ? "Waiting for a free worker" : "Working")
        : job.status === "canceled"
          ? "Cancelled"
          : `Done ${ago(job.finishedAt)}`;
  return (
    <div className={`aj aj-${job.status}`} style={{ "--p": `${Math.round(job.progress * 100)}%` } as CSSProperties}>
      <span className="aj-ic">
        {active ? <span className="spin" /> : <Icon name={job.status === "done" ? "check" : "x"} size={15} stroke={2.4} />}
      </span>
      <span className="aj-t">
        <b>{job.title || job.kind}</b>
        <small>{sub}</small>
      </span>
      {active && <span className="aj-pct">{Math.round(job.progress * 100)}%</span>}
      {active && <i className="aj-bar" />}
    </div>
  );
}

function Activity({ size }: WidgetProps) {
  const q = useJobs();
  const { data, isPending } = q;
  const jobs = data?.items ?? [];
  const active = jobs.filter(isActive);
  // Lines that fit: a row is 76 px plus an 18 px gap; header and padding take about 74 px, a line 46 px.
  const room = Math.max(1, Math.floor((size.h * 76 + (size.h - 1) * 18 - 74) / 46));
  const shown = [...active, ...jobs.filter((j) => !isActive(j))].slice(0, room);
  return (
    <>
      <WidgetHeader icon="bolt" title="Activity">
        {active.length > 0 ? <span className="wh-live">{active.length} running</span> : jobs.length > 0 && <MoreLink to="/settings/activity">All</MoreLink>}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : shown.length === 0 ? (
        <WidgetEmpty title="All quiet">Uploads, conversions and lookups show their progress here.</WidgetEmpty>
      ) : (
        <div className="aj-list">
          {shown.map((j) => (
            <JobLine key={j.id} job={j} />
          ))}
        </div>
      )}
    </>
  );
}

export default defineWidget({
  type: "activity",
  name: "Activity",
  desc: "Uploads, conversions and other background work, live",
  icon: "bolt",
  size: { w: 4, h: 4 },
  Component: Activity,
});
