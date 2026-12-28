// Settings that are saved as a whole object. Two quick changes must reach the
// server in order, and the second must be built on the first: give the
// mutation a `scope` (one at a time) and a `mutationKey`, and use these.
import { useMutationState, type MutationKey, type QueryClient } from "@tanstack/react-query";

/**
 * The settings to show and to build the next change on: the newest ones still
 * being saved, else the server's. An answer that arrives while saves wait (a
 * live update) can be older than them, so it never replaces them.
 */
export function useNewestSave<T>(mutationKey: MutationKey, saved: T | undefined): T | undefined {
  const pending = useMutationState({
    filters: { mutationKey, status: "pending" },
    select: (m) => m.state.variables as T,
  });
  return pending.at(-1) ?? saved;
}

/** In onSuccess and onSettled: no newer save is waiting, whose values this one's answer would undo. */
export const isLastSave = (qc: QueryClient, mutationKey: MutationKey) => qc.isMutating({ mutationKey }) <= 1;
