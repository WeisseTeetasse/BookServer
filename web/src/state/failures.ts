import { create } from "zustand";

/**
 * Things that did not work and have no other place on screen: shown by
 * <Failures/> until dismissed, tried again or done after all. Failed
 * mutations arrive here by themselves (api/queryClient.ts).
 */
export interface Failure {
  /** One message per title: a later failure of the same thing replaces the earlier one. */
  title: string;
  text: string;
  /** Does it again; left out when that cannot help. */
  retry?: () => void;
}

/** More than this at once only says the same (the server is down). */
const KEPT = 3;

interface FailuresState {
  list: Failure[];
  report: (f: Failure) => void;
  dismiss: (title: string) => void;
}

export const useFailures = create<FailuresState>((set) => ({
  list: [],
  report: (f) => set((s) => ({ list: [...s.list.filter((x) => x.title !== f.title), f].slice(-KEPT) })),
  dismiss: (title) => set((s) => (s.list.some((x) => x.title === title) ? { list: s.list.filter((x) => x.title !== title) } : s)),
}));
