// Data hooks for shelves (feat/shelves). Every key starts with "books", so
// `library` events (a book changed, so a smart shelf may have too) refresh
// them, and `shelves` events refresh them together with the book lists.
import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, unwrap, type BookPage, type BookSummary } from "./client";
import type { components } from "./schema";
import { STATUS_LABEL } from "./status";
import { useShownHere, type Inline } from "./queryClient";

export type Shelf = components["schemas"]["Shelf"];
export type ShelfList = components["schemas"]["ShelfList"];
export type ShelfFilter = components["schemas"]["ShelfFilter"];
export type ShelfSort = components["schemas"]["ShelfSort"];
export type ShelfRef = components["schemas"]["ShelfRef"];
export type StatusShelf = components["schemas"]["StatusShelf"];
export type ShelfCreate = components["schemas"]["ShelfCreate"];
export type ShelfUpdate = components["schemas"]["ShelfUpdate"];

export const skeys = {
  all: ["books", "shelves"] as const,
  list: ["books", "shelves", "list"] as const,
  one: (id: number) => ["books", "shelves", "one", id] as const,
  ofBook: (bookId: number) => ["books", "shelves", "ofBook", bookId] as const,
  languages: ["books", "languages"] as const,
};

export function useShelves() {
  return useQuery({
    queryKey: skeys.list,
    queryFn: async () => unwrap(await api.GET("/shelves")),
    placeholderData: keepPreviousData,
  });
}

export function useShelf(id: number) {
  const qc = useQueryClient();
  return useQuery({
    queryKey: skeys.one(id),
    queryFn: async () => unwrap(await api.GET("/shelves/{shelfId}", { params: { path: { shelfId: id } } })),
    // Show the card's data from the list at once, if we came from there.
    placeholderData: () => qc.getQueryData<ShelfList>(skeys.list)?.items.find((s) => s.id === id),
  });
}

/** Shelves a book is on (manual) or matches (smart). */
export function useBookShelves(bookId: number, enabled = true) {
  return useQuery({
    enabled,
    queryKey: skeys.ofBook(bookId),
    queryFn: async () =>
      unwrap(await api.GET("/books/{bookId}/shelves", { params: { path: { bookId } } })).items,
  });
}

export function useLanguages() {
  return useQuery({
    queryKey: skeys.languages,
    queryFn: async () => unwrap(await api.GET("/library/languages")).items,
    staleTime: 60_000,
  });
}

function putShelf(qc: QueryClient, shelf: Shelf) {
  qc.setQueryData(skeys.one(shelf.id), shelf);
  qc.setQueryData<ShelfList>(skeys.list, (old) => {
    if (!old) return old;
    const i = old.items.findIndex((s) => s.id === shelf.id);
    return { ...old, items: i >= 0 ? old.items.with(i, shelf) : [...old.items, shelf] };
  });
}

/** After a change the server answers with the shelf; book lists refetch. */
function refreshBooks(qc: QueryClient) {
  qc.invalidateQueries({ queryKey: ["books", "list"] });
  qc.invalidateQueries({ queryKey: ["books", "counts"] });
  qc.invalidateQueries({ queryKey: ["books", "shelves", "ofBook"] });
}

export function useCreateShelf() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The shelf was not made", inline: useShownHere() },
    mutationFn: async (body: ShelfCreate) => unwrap(await api.POST("/shelves", { body })),
    onSuccess: (shelf) => {
      putShelf(qc, shelf);
      refreshBooks(qc);
    },
  });
}

/** Changes a shelf; the screen shows the new name, sort, ... at once. */
export function useUpdateShelf(id: number, inline?: Inline) {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The shelf was not changed", inline },
    mutationFn: async (body: ShelfUpdate) =>
      unwrap(await api.PATCH("/shelves/{shelfId}", { params: { path: { shelfId: id } }, body })),
    onMutate: async (body) => {
      const prev = qc.getQueryData<Shelf>(skeys.one(id));
      if (prev) putShelf(qc, { ...prev, ...body, description: body.description === "" ? undefined : (body.description ?? prev.description) } as Shelf);
      return { prev };
    },
    onError: (_e, _b, ctx) => {
      if (ctx?.prev) putShelf(qc, ctx.prev);
    },
    onSuccess: (shelf, body) => {
      putShelf(qc, shelf);
      if (body.filter) refreshBooks(qc);
    },
  });
}

export function useDeleteShelf(inline?: Inline) {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The shelf was not deleted", inline },
    mutationFn: async (id: number) => {
      const res = await api.DELETE("/shelves/{shelfId}", { params: { path: { shelfId: id } } });
      if (!res.response.ok) unwrap(res);
    },
    // Nothing is refetched here: the shelf's own page is still open and would
    // ask for a shelf that is gone. The `shelves` event refreshes the rest.
    onSuccess: (_d, id) => {
      qc.setQueryData<ShelfList>(skeys.list, (old) => old && { ...old, items: old.items.filter((s) => s.id !== id) });
      void qc.invalidateQueries({ queryKey: skeys.list });
      void qc.invalidateQueries({ queryKey: ["books", "shelves", "ofBook"] });
    },
  });
}

/** Reorders the shelves (drag and drop on the Shelves page). */
export function useOrderShelves() {
  const qc = useQueryClient();
  return useMutation({
    meta: { failed: "The new order of your shelves was not saved" },
    mutationFn: async (shelfIds: number[]) => unwrap(await api.PUT("/shelves/order", { body: { shelfIds } })),
    onMutate: (ids) => {
      qc.setQueryData<ShelfList>(skeys.list, (old) => {
        if (!old) return old;
        const by = new Map(old.items.map((s) => [s.id, s]));
        const items = ids.map((i) => by.get(i)).filter((s): s is Shelf => !!s);
        return { ...old, items: [...items, ...old.items.filter((s) => !ids.includes(s.id))] };
      });
    },
    onSuccess: (list) => qc.setQueryData(skeys.list, list),
    onError: () => qc.invalidateQueries({ queryKey: skeys.list }),
  });
}

type BooksOp = "add" | "remove" | "move";
const opPath = {
  add: "/shelves/{shelfId}/books",
  remove: "/shelves/{shelfId}/books/remove",
  move: "/shelves/{shelfId}/books/move",
} as const;

/**
 * Puts books on a manual shelf, takes them off or reorders them. A book's
 * own shelf list (book page) changes at once; lists refetch after.
 */
export function useShelfBooks(inline?: Inline) {
  const qc = useQueryClient();
  return useMutation({
    meta: {
      failed: (v: { shelf: { name: string }; op: BooksOp }) =>
        v.op === "add" ? `Nothing was put on “${v.shelf.name}”` : v.op === "remove" ? `Nothing was taken off “${v.shelf.name}”` : `The new order of “${v.shelf.name}” was not saved`,
      inline,
    },
    mutationFn: async (v: { shelf: { id: number; name: string }; op: BooksOp; bookIds: number[]; before?: number; /** Runs once it is done, also by Try again. */ done?: () => void }) =>
      unwrap(
        await api.POST(opPath[v.op], {
          params: { path: { shelfId: v.shelf.id } },
          body: { bookIds: v.bookIds, before: v.before },
        }),
      ),
    onMutate: ({ shelf, op, bookIds, before }) => {
      if (op === "move") {
        // Reorder what is on screen at once (a shelf shown whole, in its own order).
        for (const [key, page] of qc.getQueriesData<BookPage>({ queryKey: ["books", "list"] })) {
          const p = key[2] as { shelfId?: number; sort?: string; order?: string; status?: string; offset?: number } | undefined;
          if (!page || p?.shelfId !== shelf.id || p.sort !== "shelf" || p.status || p.offset || page.items.length < page.total) continue;
          const desc = p.order === "desc";
          const list = desc ? [...page.items].reverse() : [...page.items];
          const moving = bookIds.map((id) => list.find((b) => b.id === id)).filter((b): b is BookSummary => !!b);
          const rest = list.filter((b) => !bookIds.includes(b.id));
          const at = before === undefined ? rest.length : Math.max(0, rest.findIndex((b) => b.id === before));
          rest.splice(at, 0, ...moving);
          qc.setQueryData<BookPage>(key, { ...page, items: desc ? rest.reverse() : rest });
        }
        return;
      }
      for (const b of bookIds) {
        qc.setQueryData<ShelfRef[]>(skeys.ofBook(b), (old) => {
          if (!old) return old;
          const without = old.filter((s) => s.id !== shelf.id);
          return op === "add" ? [...without, { id: shelf.id, name: shelf.name, kind: "manual" }] : without;
        });
      }
    },
    onSuccess: (s, { done }) => {
      done?.();
      putShelf(qc, s);
      refreshBooks(qc);
    },
    // Put the server's state back: the shelves, and the book lists a move
    // reordered on screen (they live under "books", "list", not under shelves).
    onError: () => {
      qc.invalidateQueries({ queryKey: skeys.all });
      refreshBooks(qc);
    },
  });
}

/** Words for a smart shelf's rule, e.g. "Read · rated 4+ · added in the last 30 days". */
export function describeFilter(
  f: ShelfFilter | undefined,
  names: { author?: string; series?: string; shelf?: string; list?: string } = {},
): string {
  if (!f) return "";
  const parts: string[] = [];
  if (f.status) parts.push(STATUS_LABEL[f.status]);
  if (f.q) parts.push(`“${f.q}”`);
  if (f.authorId) parts.push(names.author ? `by ${names.author}` : "one author");
  if (f.seriesId) parts.push(names.series ? `in ${names.series}` : "one series");
  if (f.shelfId) parts.push(names.shelf ? `on ${names.shelf}` : "on another shelf");
  if (f.minRating) parts.push(`rated ${f.minRating}+`);
  if (f.language) parts.push(f.language.toUpperCase());
  if (f.addedWithinDays) parts.push(`added in the last ${f.addedWithinDays} days`);
  if (f.hardcoverListId) parts.push(names.list ? `on Hardcover list ${names.list}` : "on a Hardcover list");
  return parts.length ? parts.join(" · ") : "Every book";
}
