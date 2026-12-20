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
    // Its card says so (UploadDropZone), on every page.
    meta: { failed: "The upload failed", inline: true },
    mutationFn: async ({ files, duplicates }: { files: File[]; duplicates?: DuplicatePolicy }) => {
      const store = useUploads.getState();
      const id = uploadId();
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
        store.watch(job.id);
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

/**
 * A local id for one upload. Not the browser's random UUID: it exists only
 * on HTTPS or localhost, and the server is reached over plain http on the
 * home network, where it is undefined and every upload threw before sending.
 */
let uploadSeq = 0;
export function uploadId(): string {
  uploadSeq += 1;
  return `up-${Date.now().toString(36)}-${uploadSeq}-${Math.random().toString(36).slice(2, 8)}`;
}

/** Stops an upload that is still sending. */
export function abortUpload(id: string) {
  controllers.get(id)?.abort();
}

/**
 * Collects the files of a drop, walking into dropped folders. Call it in the
 * drop handler before anything is awaited: the browser empties the
 * DataTransfer once the handler returns, so everything is read from it
 * synchronously first.
 *
 * Plain files come from getAsFile(), never from FileSystemFileEntry.file():
 * Safari fails file() for most of a multi-file Finder drop (it answers
 * NotFoundError once the drop event is over), which dropped every book.
 * Entries are used only to walk folders. A file inside a folder that cannot
 * be read is counted in `unreadable` instead of failing the whole drop.
 */
export async function filesFromDrop(dt: DataTransfer): Promise<DroppedFiles> {
  const out: File[] = [];
  const folders: FileSystemDirectoryEntry[] = [];
  const items = Array.from(dt.items ?? []).filter((i) => i.kind === undefined || i.kind === "file");
  for (const item of items) {
    const entry = item.webkitGetAsEntry?.();
    if (entry?.isDirectory) {
      folders.push(entry as FileSystemDirectoryEntry);
      continue;
    }
    const file = item.getAsFile?.();
    if (file) out.push(file);
  }
  if (items.length === 0) out.push(...Array.from(dt.files ?? []));

  let unreadable = 0;
  const walk = async (dir: FileSystemDirectoryEntry): Promise<void> => {
    const reader = dir.createReader();
    // readEntries returns at most ~100 entries per call.
    for (;;) {
      const batch = await new Promise<FileSystemEntry[]>((res, rej) => reader.readEntries(res, rej));
      if (batch.length === 0) break;
      for (const c of batch) {
        if (c.isDirectory) await walk(c as FileSystemDirectoryEntry);
        else if (c.isFile) {
          try {
            out.push(await new Promise<File>((res, rej) => (c as FileSystemFileEntry).file(res, rej)));
          } catch {
            unreadable++;
          }
        }
      }
    }
  };
  for (const d of folders) {
    try {
      await walk(d);
    } catch {
      unreadable++;
    }
  }
  return { files: out, unreadable };
}

export interface DroppedFiles {
  files: File[];
  /** Files (or whole folders) the browser would not hand over. */
  unreadable: number;
}
