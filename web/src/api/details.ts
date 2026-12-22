// A book's editable details and the covers it can show (feat/edit-metadata).
// The keys are not under "books": a library event must not refetch the form
// while it is being filled in, nor ask Hardcover for the covers again.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "./client";
import type { components } from "./schema";
import { upsertJob } from "./events";
import { keys } from "./keys";
import { useShownHere } from "./queryClient";

export type BookDetails = components["schemas"]["BookDetails"];
export type BookDetailValues = components["schemas"]["BookDetailValues"];
export type BookDetailField = components["schemas"]["BookDetailField"];
export type BookCoverOption = components["schemas"]["BookCoverOption"];

/** Always fetched anew when the form opens. */
export function useBookDetails(id: number) {
  return useQuery({
    queryKey: keys.bookDetails(id),
    queryFn: async () => unwrap(await api.GET("/books/{bookId}/details", { params: { path: { bookId: id } } })),
    staleTime: Infinity,
    gcTime: 0,
  });
}

export type DetailsChange = { set?: BookDetailValues; reset?: BookDetailField[] };

export function useUpdateBookDetails(id: number) {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The book's details were not saved", inline: useShownHere() },
    mutationFn: async (body: DetailsChange) =>
      unwrap(await api.PATCH("/books/{bookId}/details", { params: { path: { bookId: id } }, body })),
    // The book, its author and series and every list it is in.
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.books }),
  });
}

export function useBookCovers(id: number) {
  return useQuery({
    queryKey: keys.bookCovers(id),
    queryFn: async () => unwrap(await api.GET("/books/{bookId}/covers", { params: { path: { bookId: id } } })),
    staleTime: 5 * 60_000,
    retry: false, // the server has tried several times already
  });
}

/** Starts the job that changes the cover. */
export function useChooseCover(id: number) {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The cover was not changed", inline: useShownHere() },
    mutationFn: async (c: Pick<BookCoverOption, "source"> & { imageUrl?: string }) =>
      unwrap(await api.PUT("/books/{bookId}/covers", { params: { path: { bookId: id } }, body: c })),
    onSuccess: (job) => upsertJob(qc, job),
  });
}
