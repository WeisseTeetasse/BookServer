// Optimistic edits (TanStack Query + mocked server): the cache shows the change at once and the server's state again after a failure.
import { act, waitFor } from "@testing-library/react";
import { useQuery } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import type { Book, Job } from "./client";
import { useBook, useUpdateReading } from "./library";
import { useBooks, useCancelJob, useJobs, useSavePref, usePref } from "./hooks";
import { useShelf, useShelfBooks, useShelves, useUpdateShelf, useBookShelves, type Shelf, type ShelfRef } from "./shelves";
import { useMetadataSettings, useResolveReview, useReviewQueue, useSetMetadataSettings, type MetadataSettings, type ReviewPage } from "./review";
import { useLogSettings, useSetLogLevel } from "./logs";
import { keys } from "./keys";
import { apiError, deferred, json, sent, serve, write, writes } from "../test/http";
import { book, fullBook, job, page } from "../test/data";
import { renderHookWithQuery } from "../test/render";

describe("reading status and rating (useUpdateReading)", () => {
  function setup(start: Partial<Book> = {}) {
    let server = fullBook({ id: 7, title: "Quiet Harbour", status: "want", rating: 3, ...start });
    const answer = deferred<Response>();
    serve({
      "GET /api/books/7": () => json(server),
      "GET /api/books": () => json(page([server, book({ id: 8 })])),
      "PATCH /api/books/7/reading": () => answer.promise,
    });
    const view = renderHookWithQuery(() => ({
      upd: useUpdateReading(7),
      one: useBook(7),
      list: useBooks({ sort: "added" }),
    }));
    return {
      ...view,
      answer,
      setServer: (b: Partial<Book>) => (server = { ...server, ...b }),
      shown: () => ({
        one: view.result.current.one.data,
        inList: view.result.current.list.data?.items.find((b) => b.id === 7),
      }),
    };
  }

  it("shows the new status in the book and in every list at once, and the old one after the server fails", async () => {
    const t = setup();
    await waitFor(() => expect(t.shown().inList?.status).toBe("want"));
    await waitFor(() => expect(t.shown().one?.status).toBe("want"));

    act(() => t.result.current.upd.mutate({ status: "reading" }));
    await waitFor(() => expect(t.shown().one?.status).toBe("reading"));
    expect(t.shown().inList?.status).toBe("reading");
    expect(sent("PATCH", "/api/books/7/reading")).toHaveLength(1);

    t.answer.resolve(apiError(500, "database is locked"));
    await waitFor(() => expect(t.result.current.upd.isError).toBe(true));
    expect(t.result.current.upd.error?.message).toBe("database is locked");
    await waitFor(() => expect(t.shown().one?.status).toBe("want"));
    await waitFor(() => expect(t.shown().inList?.status).toBe("want"));
  });

  it("sends only the status (never progress) and takes the server's answer, which applies its rules", async () => {
    const t = setup({ status: "reading", progress: 0.4 });
    await waitFor(() => expect(t.shown().one?.status).toBe("reading"));
    act(() => t.result.current.upd.mutate({ status: "read" }));
    await waitFor(() => expect(sent("PATCH", "/api/books/7/reading")[0]?.body).toEqual({ status: "read" }));
    // The server decides that a finished book is at 100 %.
    t.setServer({ status: "read", progress: 1 });
    t.answer.resolve(json(fullBook({ id: 7, title: "Quiet Harbour", status: "read", progress: 1, rating: 3 })));
    await waitFor(() => expect(t.result.current.upd.isSuccess).toBe(true));
    expect(t.shown().one).toMatchObject({ status: "read", progress: 1 });
    expect(writes()).toEqual([write("PATCH", "/api/books/7/reading", { status: "read" })]);
  });

  it("shows a new rating at once; 0 clears it", async () => {
    const t = setup();
    await waitFor(() => expect(t.shown().one?.rating).toBe(3));
    act(() => t.result.current.upd.mutate({ rating: 4.5 }));
    await waitFor(() => expect(t.shown().one?.rating).toBe(4.5));
    expect(t.shown().inList?.rating).toBe(4.5);
    expect(t.shown().one?.status).toBe("want"); // only what was sent changes
    t.answer.resolve(json(fullBook({ id: 7, status: "want", rating: 4.5 })));
    await waitFor(() => expect(t.result.current.upd.isSuccess).toBe(true));

    const second = deferred<Response>();
    serve({
      "GET /api/books/7": () => json(fullBook({ id: 7, status: "want", rating: 4.5 })),
      "GET /api/books": () => json(page([fullBook({ id: 7, status: "want", rating: 4.5 })])),
      "PATCH /api/books/7/reading": () => second.promise,
    });
    act(() => t.result.current.upd.mutate({ rating: 0 }));
    await waitFor(() => expect(t.shown().one?.rating).toBeUndefined());
    expect(sent("PATCH", "/api/books/7/reading").at(-1)?.body).toEqual({ rating: 0 });
    second.resolve(json(fullBook({ id: 7, status: "want" })));
    await waitFor(() => expect(t.result.current.upd.isSuccess).toBe(true));
    expect(writes()).toEqual([
      write("PATCH", "/api/books/7/reading", { rating: 4.5 }),
      write("PATCH", "/api/books/7/reading", { rating: 0 }),
    ]);
  });

  it("shows what the grid knows about a book while its page loads", async () => {
    const held = deferred<Response>();
    serve({
      "GET /api/books": () => json(page([book({ id: 7, title: "Quiet Harbour" })])),
      "GET /api/books/7": () => held.promise,
    });
    const { result, qc } = renderHookWithQuery(() => useBooks({ sort: "added" }));
    await waitFor(() => expect(result.current.data?.items).toHaveLength(1));
    const one = renderHookWithQuery(() => useBook(7), qc);
    expect(one.result.current.data?.title).toBe("Quiet Harbour");
    expect(one.result.current.isPlaceholderData).toBe(true);
    held.resolve(json(fullBook({ id: 7, title: "Quiet Harbour" })));
    await waitFor(() => expect(one.result.current.isPlaceholderData).toBe(false));
  });
});

describe("shelves", () => {
  const shelf = (p: Partial<Shelf> = {}): Shelf => ({
    id: 3,
    name: "Beach",
    kind: "manual",
    sort: "shelf",
    order: "asc",
    bookCount: 2,
    readCount: 0,
    covers: [],
    createdAt: "2026-12-01T10:00:00Z",
    updatedAt: "2026-12-01T10:00:00Z",
    ...p,
  });

  it("renames a shelf on screen at once and puts the old name back when the server refuses", async () => {
    const answer = deferred<Response>();
    serve({
      "GET /api/shelves": { items: [shelf(), shelf({ id: 4, name: "Winter" })], statuses: [] },
      "GET /api/shelves/3": shelf(),
      "PATCH /api/shelves/3": () => answer.promise,
    });
    const { result } = renderHookWithQuery(() => ({ list: useShelves(), one: useShelf(3), upd: useUpdateShelf(3) }));
    await waitFor(() => expect(result.current.one.data?.name).toBe("Beach"));
    await waitFor(() => expect(result.current.list.data?.items).toHaveLength(2));

    act(() => result.current.upd.mutate({ name: "Summer" }));
    await waitFor(() => expect(result.current.one.data?.name).toBe("Summer"));
    expect(result.current.list.data?.items.map((s) => s.name)).toEqual(["Summer", "Winter"]);

    answer.resolve(apiError(409, "a shelf with that name exists"));
    await waitFor(() => expect(result.current.upd.isError).toBe(true));
    expect(result.current.one.data?.name).toBe("Beach");
    expect(result.current.list.data?.items.map((s) => s.name)).toEqual(["Beach", "Winter"]);
  });

  it("puts a book on a shelf on its page at once, and takes it off again when the server fails", async () => {
    const answer = deferred<Response>();
    serve({
      "GET /api/books/7/shelves": { items: [] as ShelfRef[] },
      "POST /api/shelves/3/books": () => answer.promise,
    });
    const { result } = renderHookWithQuery(() => ({ mine: useBookShelves(7), op: useShelfBooks() }));
    await waitFor(() => expect(result.current.mine.data).toEqual([]));
    act(() => result.current.op.mutate({ shelf: { id: 3, name: "Beach" }, op: "add", bookIds: [7] }));
    await waitFor(() => expect(result.current.mine.data).toEqual([{ id: 3, name: "Beach", kind: "manual" }]));
    expect(sent("POST", "/api/shelves/3/books")[0]).toBeDefined();
    answer.resolve(apiError(500));
    await waitFor(() => expect(result.current.op.isError).toBe(true));
    await waitFor(() => expect(result.current.mine.data).toEqual([]));
  });

  it("reorders a shelf shown whole in its own order at once", async () => {
    const items = [1, 2, 3, 4].map((id) => book({ id }));
    const answer = deferred<Response>();
    serve({ "POST /api/shelves/3/books/move": () => answer.promise });
    const { result, qc } = renderHookWithQuery(() => useShelfBooks());
    const asc = keys.booksList({ shelfId: 3, sort: "shelf", order: "asc", offset: 0, limit: 120 });
    const other = keys.booksList({ shelfId: 3, sort: "title", order: "asc", offset: 0, limit: 120 });
    qc.setQueryData(asc, page(items));
    qc.setQueryData(other, page(items));
    act(() => result.current.mutate({ shelf: { id: 3, name: "Beach" }, op: "move", bookIds: [4], before: 2 }));
    await waitFor(() => expect(qc.getQueryData<ReturnType<typeof page>>(asc)!.items.map((b) => b.id)).toEqual([1, 4, 2, 3]));
    // A list in another sort is not the shelf's order: left for the refetch.
    expect(qc.getQueryData<ReturnType<typeof page>>(other)!.items.map((b) => b.id)).toEqual([1, 2, 3, 4]);
    expect(sent("POST", "/api/shelves/3/books/move")[0]?.body).toEqual({ bookIds: [4], before: 2 });
    answer.resolve(json(shelf()));
  });

  it("puts the shelf's order back on screen when the server refuses a move (BS-42)", async () => {
    const server = [1, 2, 3, 4].map((id) => book({ id }));
    const answer = deferred<Response>();
    serve({
      "POST /api/shelves/3/books/move": () => answer.promise,
    });
    const asc = keys.booksList({ shelfId: 3, sort: "shelf", order: "asc", offset: 0, limit: 120 });
    // The grid on screen watches the list, so the rollback's refetch runs.
    const { result: view, qc } = renderHookWithQuery(() => ({
      op: useShelfBooks(),
      list: useQuery({ queryKey: asc, queryFn: () => page(server) }),
    }));
    await waitFor(() => expect(view.current.list.data).toBeDefined());
    const ids = () => qc.getQueryData<ReturnType<typeof page>>(asc)!.items.map((b) => b.id);
    act(() => view.current.op.mutate({ shelf: { id: 3, name: "Beach" }, op: "move", bookIds: [4], before: 1 }));
    await waitFor(() => expect(ids()).toEqual([4, 1, 2, 3]));
    answer.resolve(apiError(500, "disk full"));
    await waitFor(() => expect(view.current.op.isError).toBe(true));
    await waitFor(() => expect(ids()).toEqual([1, 2, 3, 4]));
  });
});

describe("review queue (useResolveReview)", () => {
  const queue = (): ReviewPage => ({
    items: [
      { id: 1, kind: "duplicate", book: book({ id: 11 }), actions: ["keepOld", "replaceOld", "keepBoth"], createdAt: "2026-12-10T10:00:00Z" },
      { id: 2, kind: "hardcover.match", book: book({ id: 12 }), actions: ["link", "noMatch"], createdAt: "2026-12-10T10:00:00Z" },
    ],
    total: 2,
    byKind: { duplicate: 1, "hardcover.match": 1 },
  });

  it("drops a decided item and its count at once; the server's queue comes back if the decision failed", async () => {
    const answer = deferred<Response>();
    serve({ "GET /api/review": () => json(queue()), "POST /api/review/1/resolve": () => answer.promise });
    const { result } = renderHookWithQuery(() => ({ q: useReviewQueue(), resolve: useResolveReview() }));
    await waitFor(() => expect(result.current.q.data?.total).toBe(2));

    act(() => result.current.resolve.mutate({ id: 1, action: "keepBoth" }));
    await waitFor(() => expect(result.current.q.data?.items.map((i) => i.id)).toEqual([2]));
    expect(result.current.q.data).toMatchObject({ total: 1, byKind: { duplicate: 0, "hardcover.match": 1 } });
    expect(sent("POST", "/api/review/1/resolve")[0]?.body).toEqual({ action: "keepBoth" });

    answer.resolve(apiError(500));
    await waitFor(() => expect(result.current.resolve.isError).toBe(true));
    await waitFor(() => expect(result.current.q.data?.total).toBe(2));
  });
});

describe("jobs (useCancelJob)", () => {
  it("shows a running job as cancelled at once, and as running again when cancelling failed", async () => {
    const running: Job = job({ id: 5, status: "running", progress: 0.3 });
    const answer = deferred<Response>();
    serve({ "GET /api/jobs": () => json({ items: [running] }), "POST /api/jobs/5/cancel": () => answer.promise });
    const { result } = renderHookWithQuery(() => ({ jobs: useJobs(), cancel: useCancelJob() }));
    await waitFor(() => expect(result.current.jobs.data?.items[0].status).toBe("running"));
    act(() => result.current.cancel.mutate(5));
    await waitFor(() => expect(result.current.jobs.data?.items[0].status).toBe("canceled"));
    answer.resolve(apiError(500));
    await waitFor(() => expect(result.current.jobs.data?.items[0].status).toBe("running"));
  });

  it("leaves finished jobs alone", async () => {
    const done = job({ id: 6, status: "done", progress: 1 });
    serve({ "GET /api/jobs": () => json({ items: [done] }), "POST /api/jobs/6/cancel": () => json(done) });
    const { result } = renderHookWithQuery(() => ({ jobs: useJobs(), cancel: useCancelJob() }));
    await waitFor(() => expect(result.current.jobs.data?.items).toHaveLength(1));
    act(() => result.current.cancel.mutate(6));
    await waitFor(() => expect(result.current.cancel.isSuccess).toBe(true));
    expect(result.current.jobs.data?.items[0].status).toBe("done");
  });
});

describe("UI preferences (useSavePref)", () => {
  it("shows the saved value at once and null for a preference that was never saved", async () => {
    const answer = deferred<Response>();
    serve({ "GET /api/prefs/web.test": () => apiError(404, "not found"), "PUT /api/prefs/web.test": () => answer.promise });
    const { result } = renderHookWithQuery(() => ({ pref: usePref<{ a: number }>("web.test"), save: useSavePref<{ a: number }>("web.test") }));
    await waitFor(() => expect(result.current.pref.isSuccess).toBe(true));
    expect(result.current.pref.data).toBeNull();
    act(() => result.current.save.mutate({ a: 1 }));
    await waitFor(() => expect(result.current.pref.data).toEqual({ a: 1 }));
    expect(sent("PUT", "/api/prefs/web.test")[0]?.body).toEqual({ value: { a: 1 } });
    answer.resolve(json({ key: "web.test", value: { a: 1 }, updatedAt: "2026-12-17T10:00:00Z" }));
  });
});

// Each save waits for the one before it, so a slow first one cannot undo the second.
describe("quick changes in a row", () => {
  /** A server whose first PUT to `path` waits; `stored` is what it has after each save. */
  function slowFirst(path: string, start: unknown, stored: (body: never) => unknown = (b) => b) {
    const state = { value: start };
    const first = deferred<void>();
    let saves = 0;
    serve({
      [`GET ${path}`]: () => json(state.value as object),
      [`PUT ${path}`]: (r) => {
        const save = () => json((state.value = stored(r.body as never)) as object);
        return ++saves === 1 ? first.promise.then(save) : save();
      },
    });
    return { state, first };
  }

  it("Hardcover details: the second change keeps the first, also when old settings arrive in between", async () => {
    const start = { title: "auto", authors: "auto", cover: "auto" } as unknown as MetadataSettings;
    const { state, first } = slowFirst("/api/hardcover/metadata", start);
    const { result, qc } = renderHookWithQuery(() => ({ now: useMetadataSettings(), save: useSetMetadataSettings() }));
    await waitFor(() => expect(result.current.now.data).toEqual(start));
    const change = (p: object) => act(() => result.current.save.mutate({ ...result.current.now.data!, ...p }));
    change({ title: "file" });
    await waitFor(() => expect(result.current.now.data).toMatchObject({ title: "file" }));
    await act(() => qc.invalidateQueries({ queryKey: keys.hardcover })); // a sync ran
    change({ cover: "file" });
    await waitFor(() => expect(result.current.now.data).toMatchObject({ title: "file", cover: "file" }));
    expect(sent("PUT", "/api/hardcover/metadata")).toHaveLength(1);
    first.resolve();
    await waitFor(() => expect(qc.isMutating()).toBe(0));
    expect(state.value).toEqual({ ...start, title: "file", cover: "file" });
    expect(result.current.now.data).toEqual(state.value);
  });

  it("log level: the last pick is the one kept, and the switch never goes back to the one before", async () => {
    const { state, first } = slowFirst("/api/logs/settings", { level: "info" });
    const shown: (string | undefined)[] = [];
    const { result, qc } = renderHookWithQuery(() => {
      const now = useLogSettings();
      shown.push(now.data?.level);
      return { now, save: useSetLogLevel() };
    });
    await waitFor(() => expect(result.current.now.data).toEqual({ level: "info" }));
    act(() => result.current.save.mutate("debug"));
    act(() => result.current.save.mutate("warn"));
    await waitFor(() => expect(result.current.now.data).toEqual({ level: "warn" }));
    const picked = shown.length;
    first.resolve();
    await waitFor(() => expect(qc.isMutating()).toBe(0));
    expect(state.value).toEqual({ level: "warn" });
    expect(new Set(shown.slice(picked))).not.toContain("debug");
    expect(sent("GET", "/api/logs/settings")).toHaveLength(2); // at the start and after the last save
  });

  it("UI preferences: the last value is the one kept", async () => {
    const pref = (value: unknown) => ({ key: "web.test", value, updatedAt: "2026-12-17T10:00:00Z" });
    const { state, first } = slowFirst("/api/prefs/web.test", pref(1), (b: { value: unknown }) => pref(b.value));
    const { result, qc } = renderHookWithQuery(() => ({ save: useSavePref<number>("web.test") }));
    act(() => result.current.save.mutate(2));
    act(() => result.current.save.mutate(3));
    await waitFor(() => expect(sent("PUT", "/api/prefs/web.test")).toHaveLength(1));
    first.resolve();
    await waitFor(() => expect(qc.isMutating()).toBe(0));
    expect(state.value).toEqual(pref(3));
  });
});
