import { create } from "zustand";

/**
 * Uploads still sending bytes to the server. Once the server has the files
 * it answers with the import job, and from then on progress is the job's
 * (in the jobs query, kept live by the event stream); the entry then only
 * remembers the job id so a widget can follow it.
 */
export interface Upload {
  id: string;
  label: string; // "Dune.epub" or "12 files"
  files: number;
  loaded: number; // bytes sent
  total: number; // bytes to send
  state: "sending" | "sent" | "failed" | "aborted";
  jobId?: number;
  error?: string;
  startedAt: number;
}

interface UploadsState {
  uploads: Upload[];
  /** Import jobs of uploads from this window, until their outcome was shown. */
  watching: number[];
  watch: (jobId: number) => void;
  unwatch: (jobId: number) => void;
  put: (u: Upload) => void;
  patch: (id: string, p: Partial<Upload>) => void;
  remove: (id: string) => void;
}

export const useUploads = create<UploadsState>((set) => ({
  uploads: [],
  watching: [],
  watch: (jobId) => set((s) => ({ watching: s.watching.includes(jobId) ? s.watching : [...s.watching, jobId] })),
  unwatch: (jobId) => set((s) => ({ watching: s.watching.filter((j) => j !== jobId) })),
  put: (u) => set((s) => ({ uploads: [...s.uploads.filter((x) => x.id !== u.id), u] })),
  patch: (id, p) => set((s) => ({ uploads: s.uploads.map((u) => (u.id === id ? { ...u, ...p } : u)) })),
  remove: (id) => set((s) => ({ uploads: s.uploads.filter((u) => u.id !== id) })),
}));
