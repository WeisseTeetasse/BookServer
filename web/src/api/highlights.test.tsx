// Optimistic highlight edits (api/highlights.ts): which cached queries they
// patch, and that the home widget's own shape is never touched (BS-52).
import { act, renderHook } from "@testing-library/react";
import type { InfiniteData } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { useDeleteHighlight, useStarHighlight, type Highlight, type HighlightPage } from "./highlights";
import { keys } from "./keys";
import { deferred, serve } from "../test/http";
import { testQueryClient, withQuery } from "../test/render";

const hl = (id: number, p: Partial<Highlight> = {}) => ({ id, bookId: 1, kind: "highlight", text: `quote ${id}`, starred: false, ...p }) as Highlight;
const inf = (...pages: HighlightPage[]): InfiniteData<HighlightPage> => ({ pages, pageParams: pages.map((_, i) => i * 2) });

const listKey = [...keys.highlights, "list", { sort: "newest" }];
const bookKey = [...keys.highlights, "book", 1];
const widgetKey = [...keys.highlights, "widget", "stats", 0];
const summaryKey = [...keys.highlights, "summary"];

function setup() {
  const qc = testQueryClient();
  const list = inf({ items: [hl(1), hl(2)], total: 3 }, { items: [hl(3)], total: 3 });
  const forBook = inf({ items: [hl(2), hl(3)], total: 2 });
  const widget = { mode: "stats", items: [{ id: 2, text: "a" }], stats: { total: 10, books: 2 } };
  const summary = { total: 3, items: [{ bookId: 1, count: 3 }] };
  qc.setQueryData(listKey, list);
  qc.setQueryData(bookKey, forBook);
  qc.setQueryData(widgetKey, widget);
  qc.setQueryData(summaryKey, summary);
  const held = deferred<Response>();
  serve(() => held.promise); // the server's answer stays out: only the optimistic step is seen
  return { qc, list, forBook, widget, summary };
}

describe("starring a highlight", () => {
  // The reviewer's case: a highlight the widget does not show.
  it("leaves the cached home widget as it was (BS-52)", async () => {
    const { qc, widget } = setup();
    const { result } = renderHook(() => useStarHighlight(), { wrapper: withQuery(qc) });
    act(() => result.current.mutate({ id: 99, starred: true }));
    await new Promise((r) => setTimeout(r, 0));
    expect(qc.getQueryData(widgetKey)).toEqual(widget);
  });

  it("does not reshape the widget or the summary even when they hold the same id", async () => {
    const { qc, widget, summary } = setup();
    const { result } = renderHook(() => useStarHighlight(), { wrapper: withQuery(qc) });
    act(() => result.current.mutate({ id: 2, starred: true }));
    await new Promise((r) => setTimeout(r, 0));
    expect(qc.getQueryData(widgetKey)).toBe(widget);
    expect(qc.getQueryData(summaryKey)).toBe(summary);
  });

  it("stars it at once in every list and book list, keeping totals, page params and untouched pages", async () => {
    const { qc, list, forBook } = setup();
    const { result } = renderHook(() => useStarHighlight(), { wrapper: withQuery(qc) });
    act(() => result.current.mutate({ id: 2, starred: true }));
    await new Promise((r) => setTimeout(r, 0));
    const l = qc.getQueryData<InfiniteData<HighlightPage>>(listKey)!;
    expect(l.pages[0].items.map((h) => [h.id, h.starred])).toEqual([[1, false], [2, true]]);
    expect(l.pages[0].total).toBe(3);
    expect(l.pageParams).toEqual(list.pageParams);
    expect(l.pages[1]).toBe(list.pages[1]); // a page without it is the same object
    expect(l.pages[0].items[0]).toBe(list.pages[0].items[0]);
    const b = qc.getQueryData<InfiniteData<HighlightPage>>(bookKey)!;
    expect(b.pages[0].items[0]).toMatchObject({ id: 2, starred: true });
    expect(b.pages[0].items[1]).toBe(forBook.pages[0].items[1]);
  });

  it("keeps a list that does not hold the highlight as the same object", async () => {
    const { qc, list } = setup();
    const { result } = renderHook(() => useStarHighlight(), { wrapper: withQuery(qc) });
    act(() => result.current.mutate({ id: 99, starred: true }));
    await new Promise((r) => setTimeout(r, 0));
    expect(qc.getQueryData(listKey)).toBe(list);
  });
});

describe("deleting a highlight", () => {
  it("takes it out of the lists at once and counts one fewer, widget untouched", async () => {
    const { qc, widget } = setup();
    const { result } = renderHook(() => useDeleteHighlight(), { wrapper: withQuery(qc) });
    act(() => result.current.mutate(3));
    await new Promise((r) => setTimeout(r, 0));
    const l = qc.getQueryData<InfiniteData<HighlightPage>>(listKey)!;
    expect(l.pages.map((p) => [p.items.map((h) => h.id), p.total])).toEqual([[[1, 2], 2], [[], 2]]); // every page names the new total
    const b = qc.getQueryData<InfiniteData<HighlightPage>>(bookKey)!;
    expect(b.pages[0]).toMatchObject({ total: 1 });
    expect(b.pages[0].items.map((h) => h.id)).toEqual([2]);
    expect(qc.getQueryData(widgetKey)).toBe(widget);
  });
});
