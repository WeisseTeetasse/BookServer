// Settings > Activity: library books whose Hardcover record is not on the
// shelves while another record of the same book is. The sync adds nothing
// for them (no second shelf entry); the owner merges the two records on
// Hardcover and presses "Check again", which matches the book anew.
// Editions are never touched.
import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router";
import type { Job } from "../api/client";
import { useJobs } from "../api/hooks";
import { duplicatesKey, useCheckDuplicate, useHardcoverDuplicates, type HardcoverDuplicate } from "../api/hcsync";

type HCBook = HardcoverDuplicate["linked"];

export function HardcoverDuplicates() {
  const { data } = useHardcoverDuplicates();
  if (!data || data.length === 0) return null;
  return (
    <section className="tasks-group hc-dupes">
      <h2 className="tasks-title">
        Hardcover duplicates <span>The same book under two Hardcover records. Merge them on Hardcover, then check again.</span>
      </h2>
      <div className="tasks">
        {data.map((d) => (
          <DuplicateRow key={d.bookId} d={d} />
        ))}
      </div>
    </section>
  );
}

function DuplicateRow({ d }: { d: HardcoverDuplicate }) {
  const qc = useQueryClient();
  const check = useCheckDuplicate();
  const jobs = useJobs();
  const [jobId, setJobId] = useState<number>();
  const job: Job | undefined = jobId === undefined ? undefined : jobs.data?.items.find((j) => j.id === jobId);
  const finished = job && job.status !== "queued" && job.status !== "running";
  const checking = check.isPending || (jobId !== undefined && !finished);
  const stillThere = finished && job.status === "done" && (job.result as { duplicate?: boolean } | undefined)?.duplicate;

  // A finished check reloads the list: a merged book drops out of it.
  useEffect(() => {
    if (finished) qc.invalidateQueries({ queryKey: duplicatesKey });
  }, [finished, qc]);

  const outcome = check.isError
    ? `Could not check: ${check.error.message}`
    : job?.status === "failed"
      ? `The check failed: ${job.error ?? "unknown error"}`
      : stillThere
        ? "Still two records on Hardcover."
        : "";
  return (
    <div className="task hc-dupe">
      <div className="hc-dupe-main">
        <div className="hc-dupe-book">
          <Link to={`/books/${d.bookId}`}>
            <b>{d.title}</b>
          </Link>
          {outcome && <small className={stillThere ? "" : "bad"}>{outcome}</small>}
        </div>
        <Record label="Linked to" b={d.linked} />
        <Record label="On your shelves" b={d.shelved} />
        <button
          type="button"
          className="btn btn-small"
          disabled={checking}
          onClick={() => check.mutate(d.bookId, { onSuccess: (j) => setJobId(j.id) })}
        >
          {checking ? "Checking…" : "Check again"}
        </button>
      </div>
    </div>
  );
}

function Record({ label, b }: { label: string; b: HCBook }) {
  const name = `${b.title}${b.authors.length ? ` · ${b.authors.join(", ")}` : ""}`;
  return (
    <div className="hc-dupe-rec">
      <small>{label}</small>
      {b.url ? (
        <a className="lnk" href={b.url} target="_blank" rel="noreferrer" title={name}>
          {name}
        </a>
      ) : (
        <span title={name}>{name}</span>
      )}
      <small>Hardcover #{b.id}</small>
    </div>
  );
}
