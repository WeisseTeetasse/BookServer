import { useEffect, useState } from "react";
import type { Job } from "../api/client";
import { useJobs } from "../api/hooks";
import type { ImportResult } from "../api/uploads";
import { useUploads } from "../state/uploads";
import { Dialog } from "./overlay";
import "./shelves.css";

type Problem = { jobId: number; failed: ImportResult["failed"] };

/**
 * A popup for files an upload from this window could not import (not an
 * EPUB, broken, too large). The import runs in the background, so this
 * watches the upload's job and speaks up once it is over.
 */
export function ImportProblems() {
  const watching = useUploads((s) => s.watching);
  const unwatch = useUploads((s) => s.unwatch);
  const jobs = useJobs().data?.items;
  const [shown, setShown] = useState<Problem | null>(null);

  useEffect(() => {
    if (!jobs || shown) return;
    for (const id of watching) {
      const j = jobs.find((x: Job) => x.id === id);
      if (!j || j.status === "queued" || j.status === "running") continue;
      unwatch(id);
      const failed = (j.result as ImportResult | undefined)?.failed ?? [];
      if (failed.length > 0) {
        setShown({ jobId: id, failed });
        return;
      }
    }
  }, [jobs, watching, shown, unwatch]);

  if (!shown) return <span hidden data-testid="import-problems-idle" />;
  const n = shown.failed.length;
  const close = () => setShown(null);
  return (
    <Dialog title={n === 1 ? "A book was not added" : `${n} books were not added`} onClose={close}>
      <ul className="import-problems">
        {shown.failed.map((f, i) => (
          <li key={i}>
            <b>{f.file}</b>
            <small>{f.error}</small>
          </li>
        ))}
      </ul>
      <div className="dlg-actions">
        <button type="button" className="btn-dark" onClick={close} autoFocus>
          OK
        </button>
      </div>
    </Dialog>
  );
}
