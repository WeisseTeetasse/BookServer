// A connection that drops for a moment (pass 6, bug 3): what a page already
// shows, and what was typed into it, stays. "Not in the library" is said only
// when the server says so; with nothing to show there is a Try again.
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { QueryClient } from "@tanstack/react-query";
import type { ComponentType, ReactElement } from "react";
import { describe, expect, it } from "vitest";
import type { ReviewItem } from "../api/review";
import { ReviewPage } from "../review/ReviewPage";
import { book, fullBook, page } from "../test/data";
import { apiError, sent, serve } from "../test/http";
import { renderAt } from "../test/render";
import { widgetDefs } from "../widgets/registry";
import type { WidgetProps } from "../widgets/types";
import { BookPage } from "./BookPage";
import { AuthorPage, SeriesPage } from "./GroupPage";
import { ShelfPage } from "./ShelvesPage";

const one = book({ id: 7, title: "Quiet Harbour", series: { id: 3, name: "Harbour Saga", index: 1 } });
const at = "2026-12-01T10:00:00Z";
const shelf = { id: 4, name: "Beach", kind: "manual", sort: "shelf", order: "asc", bookCount: 1, readCount: 0, covers: [], createdAt: at, updatedAt: at };
const values = { title: "Quiet Harbour", authors: ["Ada Example"] };
const rate: ReviewItem = { id: 1, kind: "hardcover.conflict", book: one, actions: ["keepLibrary", "keepHardcover"], createdAt: at };

const up = () =>
  serve({
    "GET /api/authors/1": { id: 1, name: "Ada Example", sortName: "Example, Ada", bookCount: 1, readCount: 0, covers: [] },
    "GET /api/series/3": { id: 3, name: "Harbour Saga", bookCount: 1, readCount: 0, authors: [], covers: [] },
    "GET /api/shelves/4": shelf,
    "GET /api/shelves": { items: [shelf], statuses: [] },
    "GET /api/library/counts": { total: 1, status: { want: 1, reading: 0, read: 0, dnf: 0 } },
    "GET /api/library/languages": { items: [] },
    "GET /api/hardcover/lists": { items: [] },
    "GET /api/home/hardcover-lists": { items: [] },
    "GET /api/books": page([one]),
    "GET /api/books/7": fullBook(one),
    "GET /api/books/7/stats": { status: "want", highlights: 0 },
    "GET /api/books/7/related": {},
    "GET /api/books/7/shelves": { items: [] },
    "GET /api/books/7/up-next": { on: false, available: false },
    "GET /api/books/7/details": { values, automatic: values, edited: [] },
    "GET /api/authors": { items: [], total: 0 },
    "GET /api/series": { items: [], total: 0 },
    "GET /api/highlights": { items: [], total: 0 },
    "GET /api/review": { items: [rate], total: 1, byKind: { "hardcover.conflict": 1 } },
    "GET /api/hardcover/sync/conflicts": { items: [] },
    "GET /api/prefs/import.metadataSource": () => apiError(404),
  });
const down = () => serve(() => Promise.reject(new TypeError("Load failed")));
/** Asks for everything again, and gives the page the time to show what came of it. */
const refresh = (qc: QueryClient) =>
  act(async () => {
    await qc.invalidateQueries();
    await new Promise((r) => setTimeout(r, 20));
  });

const Widget = widgetDefs.shelf.Component as ComponentType<WidgetProps>;
const widget = <Widget id="w1" opts={{ ...widgetDefs.shelf.defaults, shelfId: 4 }} setOpts={() => {}} size={{ w: 8, h: 4, cols: 12 }} arranging={false} />;

/** `shown`: something of the page's own; `ask`: the request it cannot do without. */
const PAGES: { name: string; ui: ReactElement; path: string; url: string; shown: string; ask: string; failed: string; gone?: string }[] = [
  { name: "book page", ui: <BookPage />, path: "/books/:bookId", url: "/books/7", shown: "Quiet Harbour", ask: "/api/books/7", failed: "This book could not be loaded", gone: "This book is not in the library" },
  { name: "author page", ui: <AuthorPage />, path: "/authors/:authorId", url: "/authors/1", shown: "Ada Example", ask: "/api/authors/1", failed: "This author could not be loaded", gone: "This author is not in the library" },
  { name: "series page", ui: <SeriesPage />, path: "/series/:seriesId", url: "/series/3", shown: "Harbour Saga", ask: "/api/series/3", failed: "This series could not be loaded", gone: "This series is not in the library" },
  { name: "shelf page", ui: <ShelfPage />, path: "/shelves/:shelfId", url: "/shelves/4", shown: "Beach", ask: "/api/shelves/4", failed: "This shelf could not be loaded", gone: "This shelf does not exist (any more)" },
  { name: "review page", ui: <ReviewPage />, path: "/review", url: "/review", shown: "Quiet Harbour", ask: "/api/review", failed: "The review queue could not be loaded" },
  { name: "shelf widget", ui: widget, path: "/", url: "/", shown: "Beach", ask: "/api/shelves/4", failed: "Couldn’t load this", gone: "This shelf is gone" },
];

describe.each(PAGES)("$name", ({ ui, path, url, shown, ask, failed, gone }) => {
  it("stays as it is when a refresh gets no answer or a server error", async () => {
    up();
    const { qc, container } = renderAt(ui, { path, url });
    await screen.findAllByText(shown);
    await waitFor(() => expect(qc.isFetching()).toBe(0));
    const before = container.innerHTML;
    for (const fail of [down, () => serve(() => apiError(500, "database is locked"))]) {
      const asked = sent("GET", ask).length;
      fail();
      await refresh(qc);
      expect(sent("GET", ask).length).toBeGreaterThan(asked);
      expect(container.innerHTML).toBe(before);
    }
  });

  it("with nothing to show, says it could not be loaded, not that it is gone", async () => {
    down();
    const { qc } = renderAt(ui, { path, url });
    expect(await screen.findByText(failed)).toBeInTheDocument();
    if (gone) expect(screen.queryByText(gone)).toBeNull();
    up();
    const again = screen.queryAllByRole("button", { name: "Try again" })[0];
    if (again) await userEvent.click(again);
    else await refresh(qc); // the review page loads by itself when the server is back
    expect((await screen.findAllByText(shown)).length).toBeGreaterThan(0);
    expect(screen.queryByText(failed)).toBeNull();
  });

  it.runIf(gone)("says it is gone once the server says so", async () => {
    up();
    const { qc } = renderAt(ui, { path, url });
    await screen.findAllByText(shown);
    serve(() => apiError(404, "not found"));
    await refresh(qc);
    expect(await screen.findByText(gone!)).toBeInTheDocument();
  });
});

describe("cover grid", () => {
  it.each([
    ["series", "/authors/1"], // grouped by series
    ["title", "/authors/1?sort=title"],
  ])("sorted by %s: says the books could not be loaded, with a retry", async (_sort, url) => {
    let broken = true;
    up();
    const answers = { "GET /api/authors/1": { id: 1, name: "Ada Example", sortName: "Example, Ada", bookCount: 1, readCount: 0, covers: [] },
      "GET /api/library/counts": { total: 1, status: { want: 1, reading: 0, read: 0, dnf: 0 } },
      "GET /api/books": () => (broken ? apiError(500, "disk full") : new Response(JSON.stringify(page([])), { headers: { "Content-Type": "application/json" } })) };
    serve(answers);
    renderAt(<AuthorPage />, { path: "/authors/:authorId", url });
    expect(await screen.findByText("These books could not be loaded")).toBeInTheDocument();
    expect(screen.getByText(/Disk full\./)).toBeInTheDocument();
    broken = false;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Nothing here")).toBeInTheDocument();
  });
});

it("the edit form keeps what was typed through a failed refresh", async () => {
  up();
  const { qc } = renderAt(<BookPage />, { path: "/books/:bookId", url: "/books/7" });
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Edit details" }));
  const title = await screen.findByRole("textbox", { name: "Title" });
  await user.clear(title);
  await user.type(title, "Typed text");
  down();
  const asked = sent("GET", "/api/books/7/details").length;
  await refresh(qc);
  expect(sent("GET", "/api/books/7/details").length).toBeGreaterThan(asked);
  expect(screen.getByRole("textbox", { name: "Title" })).toBe(title);
  expect(title).toHaveValue("Typed text");
});
