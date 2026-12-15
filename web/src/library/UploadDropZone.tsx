// Drop EPUBs anywhere in the window. Files go to the server in the
// background; a small card shows the upload until the import job takes
// over in the job tray.
import { useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { isBookFile, setDragDepth, uploadBooks, useUploads, useWindowFileDrag } from "../api/library";
import { Icon } from "./icons";
import "./library.css";

const hasFiles = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes("Files");

/** Collects files from a drop, including from dropped folders. */
async function filesFrom(dt: DataTransfer): Promise<File[]> {
  const entries = Array.from(dt.items ?? [])
    .map((i) => (i.kind === "file" ? i.webkitGetAsEntry?.() : null))
    .filter((e): e is FileSystemEntry => !!e);
  if (entries.length === 0) return Array.from(dt.files);
  const out: File[] = [];
  const walk = async (e: FileSystemEntry): Promise<void> => {
    if (e.isFile) {
      out.push(await new Promise<File>((res, rej) => (e as FileSystemFileEntry).file(res, rej)));
    } else if (e.isDirectory) {
      const reader = (e as FileSystemDirectoryEntry).createReader();
      for (;;) {
        const batch = await new Promise<FileSystemEntry[]>((res, rej) => reader.readEntries(res, rej));
        if (batch.length === 0) break;
        for (const c of batch) await walk(c);
      }
    }
  };
  for (const e of entries) await walk(e);
  return out;
}

export function UploadDropZone() {
  const qc = useQueryClient();
  const dragging = useWindowFileDrag();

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
      const files = (await filesFrom(e.dataTransfer)).filter(isBookFile);
      if (files.length) uploadBooks(qc, files);
      else useUploads.getState().add({ id: -Date.now(), names: [], bytes: 0, sent: 0, state: "failed", error: "Only EPUB files can be added" });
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
  }, [qc]);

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
      <UploadCards />
    </>
  );
}

function UploadCards() {
  const uploads = useUploads((s) => s.uploads);
  const dismiss = useUploads((s) => s.dismiss);
  if (uploads.length === 0) return null;
  return (
    <div className="upcards">
      {uploads.map((u) => {
        const label = u.names.length === 1 ? u.names[0] : `${u.names.length} books`;
        const pct = u.bytes ? Math.round((u.sent / u.bytes) * 100) : 0;
        return (
          <div key={u.id} className={`upcard ${u.state}`} role="status">
            <Icon name={u.state === "failed" ? "alert" : u.state === "done" ? "check" : "upload"} size={18} />
            <div className="upcard-t">
              <b>
                {u.state === "sending" && `Sending ${label}`}
                {u.state === "done" && `${label} received`}
                {u.state === "failed" && (u.names.length ? `Could not send ${label}` : "Nothing to add")}
              </b>
              <small>
                {u.state === "sending" && `${pct} %`}
                {u.state === "done" && "Importing in the background"}
                {u.state === "failed" && u.error}
              </small>
              {u.state === "sending" && (
                <span className="upcard-bar">
                  <i style={{ transform: `scaleX(${pct / 100})` }} />
                </span>
              )}
            </div>
            {u.state !== "sending" && (
              <button type="button" onClick={() => dismiss(u.id)} aria-label="Dismiss">
                <Icon name="x" size={14} stroke={2.3} />
              </button>
            )}
          </div>
        );
      })}
    </div>
  );
}
