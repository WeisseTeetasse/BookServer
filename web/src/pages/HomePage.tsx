import { Link } from "react-router";
import { useBooks, useCreateJob, useHealth, useJobs } from "../api/hooks";

function greeting() {
  const h = new Date().getHours();
  return h < 5 ? "Good night" : h < 12 ? "Good morning" : h < 18 ? "Good afternoon" : "Good evening";
}

export function HomePage() {
  const health = useHealth();
  const books = useBooks({ limit: 1 });
  const jobs = useJobs();
  const createJob = useCreateJob();
  const active = jobs.data?.items.filter((j) => j.status === "queued" || j.status === "running").length ?? 0;

  return (
    <div className="home">
      <section className="hero">
        <h1>{greeting()}.</h1>
        <p className="lede">
          This is the foundation build. The widget home, library and imports arrive in the next phase; this page
          checks that the server, the database and live updates work end to end.
        </p>
      </section>

      <section className="cards">
        <div className="card">
          <div className="card-label">Server</div>
          <div className="card-value">{health.data ? "Running" : health.isError ? "Unreachable" : "…"}</div>
          <div className="muted small">
            {health.data && <>Version {health.data.version} · up since {new Date(health.data.startedAt).toLocaleString()}</>}
          </div>
        </div>
        <Link to="/library" className="card">
          <div className="card-label">Library</div>
          <div className="card-value">{books.data ? books.data.total : "…"}</div>
          <div className="muted small">books</div>
        </Link>
        <Link to="/jobs" className="card">
          <div className="card-label">Background work</div>
          <div className="card-value">{jobs.data ? active : "…"}</div>
          <div className="muted small">jobs running or waiting</div>
        </Link>
        <div className="card card-action">
          <div className="card-label">Try live progress</div>
          <p className="muted small">Starts a demo job that counts to 40. Watch the tray in the corner.</p>
          <button
            className="btn"
            disabled={createJob.isPending}
            onClick={() => createJob.mutate({ kind: "demo", params: { steps: 40, delayMs: 150 } })}
          >
            Run demo job
          </button>
        </div>
      </section>
    </div>
  );
}
