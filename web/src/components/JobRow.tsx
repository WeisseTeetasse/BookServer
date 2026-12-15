import type { Job } from "../api/client";
import { useCancelJob } from "../api/hooks";
import { ProgressBar } from "./Progress";

const statusLabel: Record<Job["status"], string> = {
  queued: "Waiting",
  running: "Running",
  done: "Done",
  failed: "Failed",
  canceled: "Cancelled",
};

export function JobRow({ job, compact }: { job: Job; compact?: boolean }) {
  const cancel = useCancelJob();
  const active = job.status === "queued" || job.status === "running";
  const tone = job.status === "failed" ? "bad" : job.status === "done" ? "ok" : job.status === "canceled" ? "muted" : undefined;
  return (
    <div className={`job ${compact ? "job-compact" : ""}`}>
      <div className="job-head">
        <span className="job-title">{job.title || job.kind}</span>
        <span className={`job-status status-${job.status}`}>{statusLabel[job.status]}</span>
        {active && (
          <button className="link-btn" onClick={() => cancel.mutate(job.id)} aria-label="Cancel job">
            Cancel
          </button>
        )}
      </div>
      <ProgressBar value={job.progress} tone={tone} />
      <div className="job-msg">
        {job.status === "failed" ? job.error : job.message || (job.status === "queued" ? "Waiting for a free worker" : "")}
        {!compact && <span className="job-time">{new Date(job.createdAt).toLocaleString()}</span>}
      </div>
    </div>
  );
}
