// Drop EPUBs (or whole folders) anywhere in the window. Sending is the
// import feature's useUploadBooks; a small card shows the bytes going up
// until the import job takes over in the job tray.
import { useEffect, useState } from "react";
import { filesFromDrop, useUploadBooks } from "../api/uploads";
import { useUploads } from "../state/uploads";
import { isBookFile, setDragDepth, useWindowFileDrag } from "../api/library";
import { Icon } from "./icons";
import "./library.css";

const hasFiles = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes("Files");

export function UploadDropZone() {
  const upload = useUploadBooks();
  const dragging = useWindowFileDrag();
  const [notice, setNotice] = useState<string | null>(null);

  useEffect(() => {
    const enter = (e: DragEvent) => hasFiles(e) && setDragDepth((d) => d + 1);
    const leave = (e: DragEvent) => hasFiles(e) && setDragDepth((d) => d - 1);
    const over = (e: DragEvent) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = "copy";
    };
    const drop = async (e: DragEvent) => {
      if (!hasFiles(e) || !e.dataTransfer) return;
      e.preventDefault();
      setDragDepth(() => 0);
      const files = (await filesFromDrop(e.dataTransfer)).filter(isBookFile);
      if (files.length) upload.mutate({ files });
      else setNotice("Only EPUB files can be added.");
    };
    window.addEventListener("dragenter", enter);
    window.addEventListener("dragleave", leave);
    window.addEventListener("dragover", over);
    window.addEventListener("drop", drop);
    return () => {
      window.removeEventListener("dragenter", enter);
      window.removeEventListener("dragleave", leave);
      window.removeEventListener("dragover", over);
      window.removeEventListener("drop", drop);
    };
  }, [upload.mutate]);

  useEffect(() => {
    if (!notice) return;
    const t = window.setTimeout(() => setNotice(null), 4000);
    return () => window.clearTimeout(t);
  }, [notice]);

  return (
    <>
      {dragging && (
        <div className="dropzone" aria-live="polite">
          <div className="dropzone-card">
            <Icon name="upload" size={40} stroke={1.5} />
            <b>Drop to add to your library</b>
            <small>EPUB files or whole folders. Importing runs in the background.</small>
          </div>
        </div>
      )}
      <UploadCards notice={notice} onDismissNotice={() => setNotice(null)} />
    </>
  );
}

/** Uploads still sending, plus ones that failed. Sent ones leave after a moment. */
function UploadCards({ notice, onDismissNotice }: { notice: string | null; onDismissNotice: () => void }) {
  const uploads = useUploads((s) => s.uploads);
  const remove = useUploads((s) => s.remove);

  useEffect(() => {
    const done = uploads.filter((u) => u.state === "sent" || u.state === "aborted");
    if (!done.length) return;
    const t = window.setTimeout(() => done.forEach((u) => remove(u.id)), 3500);
    return () => window.clearTimeout(t);
  }, [uploads, remove]);

  if (uploads.length === 0 && !notice) return null;
  return (
    <div className="upcards">
      {notice && (
        <div className="upcard failed" role="status">
          <Icon name="alert" size={18} />
          <div className="upcard-t">
            <b>Nothing to add</b>
            <small>{notice}</small>
          </div>
          <button type="button" onClick={onDismissNotice} aria-label="Dismiss">
            <Icon name="x" size={14} stroke={2.3} />
          </button>
        </div>
      )}
      {uploads.map((u) => {
        const pct = u.total ? Math.round((u.loaded / u.total) * 100) : 0;
        const failed = u.state === "failed";
        return (
          <div key={u.id} className={`upcard ${failed ? "failed" : u.state === "sent" ? "done" : "sending"}`} role="status">
            <Icon name={failed ? "alert" : u.state === "sent" ? "check" : "upload"} size={18} />
            <div className="upcard-t">
              <b>
                {u.state === "sending" && `Sending ${u.label}`}
                {u.state === "sent" && `${u.label} received`}
                {u.state === "aborted" && `Stopped sending ${u.label}`}
                {failed && `Could not send ${u.label}`}
              </b>
              <small>
                {u.state === "sending" && `${pct} %`}
                {u.state === "sent" && "Importing in the background"}
                {failed && u.error}
              </small>
              {u.state === "sending" && (
                <span className="upcard-bar">
                  <i style={{ transform: `scaleX(${pct / 100})` }} />
                </span>
              )}
            </div>
            {u.state !== "sending" && (
              <button type="button" onClick={() => remove(u.id)} aria-label="Dismiss">
                <Icon name="x" size={14} stroke={2.3} />
              </button>
            )}
          </div>
        );
      })}
    </div>
  );
}
