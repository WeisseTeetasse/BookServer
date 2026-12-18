import { useRef, type CSSProperties } from "react";
import type { Job } from "../../api/client";
import { useJobs } from "../../api/hooks";
import { isBookFile } from "../../api/library";
import { useUploadBooks, abortUpload, type ImportResult } from "../../api/uploads";
import { Icon } from "../../components/Icon";
import { useUploads, type Upload } from "../../state/uploads";
import { defineWidget, type WidgetProps } from "../types";
import { MoreLink, WidgetHeader } from "../shared";
import { daysAgo } from "../shared-time";
import "./uploads.css";

// Uploads from sending the bytes to the finished import, plus the KEPUB
// conversions that follow. Files can be dropped anywhere in the window (the
// app's drop zone) or picked with the button here.

const KINDS = new Set(["import", "kepubify"]);
const active = (j: Job) => j.status === "queued" || j.status === "running";

function Line({ icon, title, sub, pct, busy, onStop }: { icon: "upload" | "check" | "x" | "books"; title: string; sub: string; pct?: number; busy?: boolean; onStop?: () => void }) {
  return (
    <div className={`up-line ${busy ? "busy" : ""}`} style={{ "--p": `${pct ?? 0}%` } as CSSProperties}>
      <span className="up-ic">{busy ? <span className="spin" /> : <Icon name={icon} size={15} stroke={2.2} />}</span>
      <span className="up-t">
        <b>{title}</b>
        <small>{sub}</small>
      </span>
      {pct != null && busy && <span className="up-pct">{Math.round(pct)}%</span>}
      {onStop && (
        <button type="button" className="up-stop" onClick={onStop} aria-label="Stop sending">
          <Icon name="x" size={13} stroke={2.4} />
        </button>
      )}
      {busy && <i className="up-bar" />}
    </div>
  );
}

function sending(u: Upload) {
  const pct = u.total ? (u.loaded / u.total) * 100 : 0;
  return <Line key={u.id} icon="upload" title={`Sending ${u.label}`} sub={`${Math.round(u.loaded / 1e6)} of ${Math.round(u.total / 1e6)} MB`} pct={pct} busy onStop={() => abortUpload(u.id)} />;
}

function importSummary(j: Job) {
  const r = j.result as ImportResult | undefined;
  if (j.status === "failed") return j.error || "Failed";
  if (j.status === "canceled") return "Cancelled";
  if (!r) return `Done ${daysAgo(j.finishedAt)}`;
  // `duplicates` are identical files: skipped, nothing to decide. Look-alikes
  // are imported and carry a review item.
  const review = r.imported.filter((i) => i.reviewItemId).length;
  const parts = [
    `${r.imported.length} added`,
    review > 0 && `${review} to review`,
    r.duplicates.length > 0 && `${r.duplicates.length} already in the library`,
    r.failed.length > 0 && `${r.failed.length} failed`,
  ].filter(Boolean);
  return `${parts.join(" · ")} · ${daysAgo(j.finishedAt)}`;
}

function Uploads({ size, arranging }: WidgetProps) {
  const uploads = useUploads((s) => s.uploads).filter((u) => u.state === "sending" || u.state === "failed");
  const jobs = (useJobs().data?.items ?? []).filter((j) => KINDS.has(j.kind));
  const upload = useUploadBooks();
  const input = useRef<HTMLInputElement>(null);

  const running = jobs.filter(active);
  const imports = running.filter((j) => j.kind === "import");
  const kepubs = running.filter((j) => j.kind === "kepubify");
  const last = jobs.find((j) => j.kind === "import" && !active(j));

  const lines = [
    ...uploads.map((u) =>
      u.state === "failed" ? <Line key={u.id} icon="x" title={`Could not send ${u.label}`} sub={u.error ?? ""} /> : sending(u),
    ),
    ...imports.map((j) => (
      <Line key={j.id} icon="books" title={j.title || "Importing"} sub={j.message || (j.status === "queued" ? "Waiting" : "Importing")} pct={j.progress * 100} busy />
    )),
  ];
  if (kepubs.length) {
    const p = kepubs.reduce((n, j) => n + j.progress, 0) / kepubs.length;
    lines.push(<Line key="kepub" icon="books" title={`Converting ${kepubs.length} book${kepubs.length === 1 ? "" : "s"} for the Kobo`} sub="KEPUB" pct={p * 100} busy />);
  }
  if (last) lines.push(<Line key={last.id} icon={last.status === "done" ? "check" : "x"} title="Last import" sub={importSummary(last)} />);

  // Lines that fit under the header and the button: a line is 46 px.
  const room = Math.max(0, Math.floor((size.h * 76 + (size.h - 1) * 18 - 74 - 54) / 46));
  const busy = uploads.some((u) => u.state === "sending") || running.length > 0;

  return (
    <>
      <WidgetHeader icon="upload" title="Uploads">
        {busy ? <span className="wh-live">Working</span> : jobs.length > 0 && <MoreLink to="/settings/jobs">History</MoreLink>}
      </WidgetHeader>
      <button
        type="button"
        className="up-drop"
        tabIndex={arranging ? -1 : 0}
        onClick={() => input.current?.click()}
      >
        <Icon name="upload" size={18} />
        <span>
          <b>Add books</b>
          <small>or drop EPUB files anywhere on the page</small>
        </span>
      </button>
      <input
        ref={input}
        type="file"
        accept=".epub,.kepub,application/epub+zip"
        multiple
        hidden
        onChange={(e) => {
          const files = Array.from(e.target.files ?? []).filter(isBookFile);
          if (files.length) upload.mutate({ files });
          e.target.value = "";
        }}
      />
      {lines.length > 0 && room > 0 && <div className="up-list">{lines.slice(0, room)}</div>}
    </>
  );
}

export default defineWidget({
  type: "uploads",
  name: "Uploads",
  desc: "Add books and follow uploads, imports and Kobo conversions",
  icon: "upload",
  size: { w: 4, h: 4 },
  Component: Uploads,
});
