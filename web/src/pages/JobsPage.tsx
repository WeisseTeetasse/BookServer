import { useCreateJob, useJobs } from "../api/hooks";
import { JobRow } from "../components/JobRow";
import { ActivityTabs } from "../activity/ActivityTabs";
import "../activity/activity.css";

export function JobsPage() {
  const { data, isPending } = useJobs();
  const createJob = useCreateJob();
  return (
    <div className="act jobs-page">
      <header className="act-head">
        <h1>Activity</h1>
        <ActivityTabs />
        <span className="grow" />
        <button className="btn" onClick={() => createJob.mutate({ kind: "demo", params: { steps: 40, delayMs: 150 } })}>
          Run demo job
        </button>
      </header>
      {!isPending && data?.items.length === 0 && <p className="muted">No background work yet.</p>}
      <div className="job-list">
        {data?.items.map((j) => <JobRow key={j.id} job={j} />)}
      </div>
    </div>
  );
}
