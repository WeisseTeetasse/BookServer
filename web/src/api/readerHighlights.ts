// The highlights of the book open in the web reader: the list with each one's
// place in the text, sending new ones (also after a signal gap), notes and
// deleting. `highlights` events refetch the list.
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { unsent } from "../reader/unsent";
import { api, ApiError, unwrap } from "./client";
import { keys } from "./keys";
import { reason, useShownHere } from "./queryClient";
import type { components } from "./schema";

export type ReaderHighlight = components["schemas"]["ReaderHighlight"];

/** `open`: the book is on screen; before that there is nothing to mark. */
export function useReaderHighlights(bookId: number, open: boolean) {
  return useQuery({
    enabled: open,
    queryKey: keys.readerHighlights(bookId),
    queryFn: async () => unwrap(await api.GET("/reader/{bookId}/highlights", { params: { path: { bookId } } })).items,
    staleTime: 60_000,
  });
}

/** Puts the server's copy into the list on screen (or takes it out, with `h` null). */
function inList(qc: QueryClient, bookId: number, id: number, h: ReaderHighlight | null) {
  qc.setQueryData<ReaderHighlight[]>(keys.readerHighlights(bookId), (old) => {
    if (!old) return old;
    const i = old.findIndex((x) => x.id === id);
    if (!h) return i < 0 ? old : old.toSpliced(i, 1);
    return i < 0 ? [...old, h] : old.with(i, h);
  });
}

async function remove(id: number) {
  const res = await api.DELETE("/highlights/{highlightId}", { params: { path: { highlightId: id } } });
  // Gone already is as good as deleted.
  if (!res.response.ok && res.response.status !== 404) unwrap(res);
}

/** Sends one waiting highlight, with whatever was done to it meanwhile. */
async function sendOne(qc: QueryClient, id: string) {
  const u = unsent.get(id);
  if (!u) return;
  const { bookId } = u;
  let saved = unwrap(
    await api.POST("/reader/{bookId}/highlights", {
      params: { path: { bookId } },
      body: { id, range: u.range, text: u.text, note: u.note },
    }),
  );
  // The note the server has. It answers an id it knows with what it stored.
  let has = saved.note;
  for (;;) {
    // It may have been noted or deleted while it was on its way.
    const now = unsent.get(id);
    if (!now) return; // another window saw to it
    if (now.deleted) {
      await remove(saved.id);
      inList(qc, bookId, saved.id, null);
      break;
    }
    if (now.note === has) {
      inList(qc, bookId, saved.id, saved);
      break;
    }
    const res = await api.PATCH("/reader/{bookId}/highlights/{highlightId}", {
      params: { path: { bookId, highlightId: saved.id } },
      body: { note: now.note },
    });
    if (res.response.status === 404) break; // deleted elsewhere: it stays deleted
    saved = unwrap(res);
    has = now.note;
  }
  unsent.remove(id);
  void qc.invalidateQueries({ queryKey: keys.readerHighlights(bookId) });
}

let running: Promise<void> | null = null;
let again = false;

async function round(qc: QueryClient) {
  for (const u of unsent.list()) {
    try {
      await sendOne(qc, u.id);
    } catch (e) {
      const refused = e instanceof ApiError && e.status < 500 && e.status !== 408 && e.status !== 429;
      if (!refused) return; // no answer: later, in the same order
      if (unsent.get(u.id)?.deleted) unsent.remove(u.id);
      else unsent.patch(u.id, { refused: reason(e) });
    }
  }
}

/** Sends everything that waits, of every book. Safe to call at any time. */
export function sendUnsent(qc: QueryClient): Promise<void> {
  if (running) {
    again = true;
    return running;
  }
  running = (async () => {
    do {
      again = false;
      await round(qc);
    } while (again);
  })().finally(() => (running = null));
  return running;
}

/** Changes the note of a saved web highlight; null removes it. */
export function useSetWebNote(bookId: number) {
  const qc = useQueryClient();
  return useMutation({
    // Without signal it fails at once and the typed text stays, rather than waiting unseen.
    networkMode: "always",
    meta: { failed: "The note was not saved", inline: useShownHere() },
    mutationFn: async ({ id, note }: { id: number; note: string | null }) =>
      unwrap(
        await api.PATCH("/reader/{bookId}/highlights/{highlightId}", {
          params: { path: { bookId, highlightId: id } },
          body: { note },
        }),
      ),
    onSuccess: (h) => inList(qc, bookId, h.id, h),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.highlights }),
  });
}

/** Moves a saved highlight to the trash; it leaves the page at once and comes back if that fails. */
export function useDeleteInReader(bookId: number) {
  const qc = useQueryClient();
  return useMutation({
    networkMode: "always",
    meta: { failed: "The highlight was not deleted", inline: useShownHere() },
    mutationFn: remove,
    onMutate: async (id: number) => {
      await qc.cancelQueries({ queryKey: keys.readerHighlights(bookId) });
      const was = qc.getQueryData<ReaderHighlight[]>(keys.readerHighlights(bookId))?.find((h) => h.id === id);
      inList(qc, bookId, id, null);
      return { was };
    },
    onError: (_e, id, before) => {
      if (before?.was) inList(qc, bookId, id, before.was);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.highlights }),
  });
}
