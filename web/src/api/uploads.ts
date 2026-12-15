// Book uploads: POST /api/uploads (multipart) with byte progress.
//
// fetch() cannot report upload progress, so this one call uses
// XMLHttpRequest. Everything after the bytes are sent (parsing, covers,
// duplicates) is the server's import job, which shows up in the jobs query
// through the event stream like any other job.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { API_ORIGIN, type Job } from "./client";
import { upsertJob } from "./events";
import { useUploads } from "../state/uploads";
import type { components } from "./schema";

export type ImportResult = components["schemas"]["ImportResult"];
export type DuplicatePolicy = "review" | "add";

export interface UploadOptions {
  /** Books that look like one already in the library: queue for review (default) or just add. */
  duplicates?: DuplicatePolicy;
  onProgress?: (loaded: number, total: number) => void;
  signal?: AbortSignal;
}

/** Sends files to the server; resolves with the queued import job. */
export function uploadBooks(files: File[], opts: UploadOptions = {}): Promise<Job> {
  return new Promise((resolve, reject) => {
    const form = new FormData();
    for (const f of files) form.append("files", f, f.name);
    const xhr = new XMLHttpRequest();
    const q = opts.duplicates ? `?duplicates=${opts.duplicates}` : "";
    xhr.open("POST", `${API_ORIGIN}/api/uploads${q}`);
    xhr.responseType = "json";
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) opts.onProgress?.(e.loaded, e.total);
    };
    xhr.onload = () => {
      if (xhr.status === 202) resolve(xhr.response as Job);
      else reject(new Error((xhr.response as { error?: string } | null)?.error ?? `upload failed (${xhr.status})`));
    };
    xhr.onerror = () => reject(new Error("upload failed: no connection to the server"));
    xhr.onabort = () => reject(new DOMException("upload aborted", "AbortError"));
    opts.signal?.addEventListener("abort", () => xhr.abort(), { once: true });
    xhr.send(form);
  });
}

/**
 * Upload hook for drop zones and file pickers. Byte progress goes to the
 * uploads store (useUploads), the resulting job into the jobs query.
 *
 *   const upload = useUploadBooks();
 *   upload.mutate({ files });
 */
export function useUploadBooks() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ files, duplicates }: { files: File[]; duplicates?: DuplicatePolicy }) => {
      const store = useUploads.getState();
      const id = crypto.randomUUID();
      const total = files.reduce((n, f) => n + f.size, 0);
      store.put({
        id,
        label: files.length === 1 ? files[0].name : `${files.length} files`,
        files: files.length,
        loaded: 0,
        total,
        state: "sending",
        startedAt: Date.now(),
      });
      const abort = new AbortController();
      controllers.set(id, abort);
      try {
        const job = await uploadBooks(files, {
          duplicates,
          signal: abort.signal,
          onProgress: (loaded, t) => store.patch(id, { loaded, total: t }),
        });
        store.patch(id, { state: "sent", loaded: total, jobId: job.id });
        upsertJob(qc, job);
        return job;
      } catch (e) {
        const aborted = e instanceof DOMException && e.name === "AbortError";
        store.patch(id, { state: aborted ? "aborted" : "failed", error: (e as Error).message });
        throw e;
      } finally {
        controllers.delete(id);
      }
    },
  });
}

const controllers = new Map<string, AbortController>();

/** Stops an upload that is still sending. */
export function abortUpload(id: string) {
  controllers.get(id)?.abort();
}

/**
 * Collects the files of a drop, walking into dropped folders. Read the
 * DataTransfer synchronously in the drop handler (call this there), since
 * the browser empties it afterwards.
 */
export async function filesFromDrop(dt: DataTransfer): Promise<File[]> {
  const entries = Array.from(dt.items)
    .map((i) => i.webkitGetAsEntry?.())
    .filter((e): e is FileSystemEntry => !!e);
  if (entries.length === 0) return Array.from(dt.files);
  const out: File[] = [];
  const walk = async (e: FileSystemEntry): Promise<void> => {
    if (e.isFile) {
      out.push(await new Promise<File>((res, rej) => (e as FileSystemFileEntry).file(res, rej)));
    } else if (e.isDirectory) {
      const reader = (e as FileSystemDirectoryEntry).createReader();
      // readEntries returns at most ~100 entries per call.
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
