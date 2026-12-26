// The Up next button of a book: whether it is on the owner's Hardcover list
// of that name. The server decides everything; `hardcover` events refresh it.
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import { keys } from "./keys";
import type { components } from "./schema";
import { useShownHere } from "./queryClient";

export type BookUpNext = components["schemas"]["BookUpNext"];

/** Asked again when the book's status changes: a book being read is not up next. */
export function useBookUpNext(bookId: number, status: string) {
  return useQuery({
    queryKey: [...keys.upNext(bookId), status],
    queryFn: async () => unwrap(await api.GET("/books/{bookId}/up-next", { params: { path: { bookId } } })),
    placeholderData: keepPreviousData,
  });
}

export function useSetUpNext(bookId: number) {
  const qc = useQueryClient();
  const queryKey = keys.upNext(bookId);
  return useMutation({
    meta: {
      failed: ({ on }: { on: boolean }) => (on ? "The book was not put on Up next" : "The book was not taken off Up next"),
      inline: useShownHere(),
    },
    mutationFn: async ({ on }: { on: boolean }) => {
      const params = { params: { path: { bookId } } };
      return unwrap(on ? await api.PUT("/books/{bookId}/up-next", params) : await api.DELETE("/books/{bookId}/up-next", params));
    },
    onMutate: async ({ on }) => {
      await qc.cancelQueries({ queryKey });
      qc.setQueriesData<BookUpNext>({ queryKey }, (old) => old && { ...old, on, waiting: undefined });
    },
    onSuccess: (now) => qc.setQueriesData<BookUpNext>({ queryKey }, now),
    onError: () => qc.invalidateQueries({ queryKey }),
  });
}
