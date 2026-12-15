import { useCreateJob, useJobs } from "../api/hooks";
import { JobRow } from "../components/JobRow";

export function JobsPage() {
  const { data, isPending } = useJobs();
  const createJob = useCreateJob();
  return (
    <div className="jobs-page">
      <div className="toolbar">
        <h1>Activity</h1>
        <button className="btn" onClick={() => createJob.mutate({ kind: "demo", params: { steps: 40, delayMs: 150 } })}>
          Run demo job
        </button>
      </div>
      {!isPending && data?.items.length === 0 && <p className="muted">No background work yet.</p>}
      <div className="job-list">
        {data?.items.map((j) => <JobRow key={j.id} job={j} />)}
      </div>
    </div>
  );
}
