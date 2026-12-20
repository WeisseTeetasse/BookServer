// Books, Authors and Series stay in the page once visited (hidden while
// another tab shows), so coming back to a tab shows the same cards at once
// instead of building them again (Safari pays for every cover image it shows
// again). A hidden tab must not follow the window's scroll or load pages, its
// selection ends when it hides, and a filter changed elsewhere drops it.
//
// jsdom lays nothing out: as in GroupGrid.test, the grid starts GRID_TOP px
// down the page and every rendered row measures ROW_H px.
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LibraryPage } from "./LibraryPage";
import { resetGridMemory } from "./VirtualGrid";
import { PAGE_SIZE, type AuthorSummary } from "../api/library";
import { json, sent, serve, type Req } from "../test/http";
import { book, page } from "../test/data";
import { renderAt } from "../test/render";

const ROW_H = 300;
const GRID_TOP = 300;

const authors = (n: number): AuthorSummary[] =>
  Array.from({ length: n }, (_, i) => ({ id: i + 1, name: `Author ${i + 1}`, sortName: `Author ${i + 1}`, bookCount: 2, readCount: 0, covers: [] }));

function books(n: number) {
  const all = Array.from({ length: n }, (_, i) => book({ id: i + 1, title: `B${i + 1}` }));
  return (r: Req) => {
    const offset = Number(r.query.get("offset") ?? 0);
    const limit = Number(r.query.get("limit") ?? PAGE_SIZE);
    const list = r.query.get("q") ? all.filter((b) => b.title.includes(r.query.get("q")!)) : all;
    return json(page(list.slice(offset, offset + limit), list.length, offset));
  };
}

function setScroll(y: number) {
  Object.defineProperty(window, "scrollY", { value: y, configurable: true });
  Object.defineProperty(window, "pageYOffset", { value: y, configurable: true });
}
async function scrollTo(y: number) {
  await act(async () => {
    setScroll(y);
    window.dispatchEvent(new Event("scroll"));
  });
}

const rect = Element.prototype.getBoundingClientRect;
beforeEach(() => {
  resetGridMemory();
  setScroll(0);
  Element.prototype.getBoundingClientRect = function (this: Element) {
    if (this.classList.contains("grid-v")) {
      const top = GRID_TOP - window.scrollY;
      return { top, y: top, bottom: top, left: 0, x: 0, right: 0, width: 0, height: 0, toJSON() {} } as DOMRect;
    }
    if (this.classList.contains("grid-row")) {
      return { top: 0, y: 0, bottom: ROW_H, left: 0, x: 0, right: 0, width: 0, height: ROW_H, toJSON() {} } as DOMRect;
    }
    return rect.call(this);
  };
});
afterEach(() => {
  Element.prototype.getBoundingClientRect = rect;
  vi.unstubAllGlobals();
  setScroll(0);
});


function setup(url = "/library") {
  serve({
    "GET /api/books": books(500),
    "GET /api/library/counts": { total: 500, status: { want: 500, reading: 0, read: 0, dnf: 0 } },
    "GET /api/library/languages": { items: [] },
    "GET /api/hardcover/lists": { items: [] },
    "GET /api/shelves": { items: [], statuses: [] },
    "GET /api/authors": (r: Req) => json({ items: r.query.get("q") ? [] : authors(300) }),
    "GET /api/series": { items: [] },
  });
  return renderAt(<LibraryPage tab="books" />, {
    url,
    path: "/library",
    routes: [
      { path: "/library/authors", element: <LibraryPage tab="authors" /> },
      { path: "/library/series", element: <LibraryPage tab="series" /> },
    ],
  });
}

const tab = (name: "Books" | "Authors" | "Series") =>
  act(async () => {
    fireEvent.click(within(screen.getByRole("navigation", { name: "Library views" })).getByRole("link", { name: name }));
  });
const tileOf = (title: string) => document.querySelector<HTMLElement>(`.tile[title^="${title},"]`);
const bookRequests = () => sent("GET", "/api/books").length;
/** Requests for any page but the first: the first is asked again (in the background) when a tab shows, like any list that comes back into view. */
const laterPages = () => sent("GET", "/api/books").filter((r) => r.query.get("offset") !== "0").length;
/** The <Activity> boundary hides a tab by hiding its top elements. */
const hidden = (el: Element) => !!el.closest('[style*="display: none"]');

describe("Library tabs are kept once visited", () => {
  it("shows the same book tiles again after Authors, without asking for them again", async () => {
    setup();
    await screen.findByTitle(/^B1,/);
    const first = tileOf("B1")!;
    const asked = bookRequests();

    await tab("Authors");
    await screen.findByText("Author 1");
    expect(tileOf("B1")).toBe(first); // still in the page
    expect(hidden(first)).toBe(true);
    expect(hidden(screen.getByText("Author 1"))).toBe(false);

    expect(bookRequests()).toBe(asked); // nothing while hidden

    await tab("Books");
    expect(tileOf("B1")).toBe(first);
    expect(hidden(first)).toBe(false);
    expect(hidden(screen.getByText("Author 1"))).toBe(true);
    expect(laterPages()).toBe(0);
  });

  it("keeps Authors too", async () => {
    setup("/library/authors");
    const card = await screen.findByText("Author 1");
    await tab("Books");
    await screen.findByTitle(/^B1,/);
    await tab("Authors");
    expect(screen.getByText("Author 1")).toBe(card);
    expect(hidden(card)).toBe(false);
  });

  it("does not build Books on a first visit to another tab", async () => {
    setup("/library/authors");
    await screen.findByText("Author 1");
    expect(bookRequests()).toBe(0);
    expect(document.querySelector(".tile")).toBeNull();
  });

  it("a hidden Books grid neither follows the window's scroll nor loads pages", async () => {
    setup();
    await screen.findByTitle(/^B1,/);
    const first = tileOf("B1")!;
    await tab("Authors");
    await screen.findByText("Author 1");
    const asked = bookRequests();

    // Deep down Authors: far past the first page of books.
    await scrollTo(GRID_TOP + 60 * ROW_H);
    expect(bookRequests()).toBe(asked);
    expect(tileOf("B1")).toBe(first);

    // Back at the top and back on Books: the same tiles, no other page asked.
    await scrollTo(0);
    await tab("Books");
    expect(tileOf("B1")).toBe(first);
    expect(laterPages()).toBe(0);
  });

  it("follows the scroll again once shown", async () => {
    setup();
    await screen.findByTitle(/^B1,/);
    await tab("Authors");
    await screen.findByText("Author 1");
    await tab("Books");
    await scrollTo(GRID_TOP + 40 * ROW_H); // 6 columns: row 40 holds book 241
    expect(await screen.findByTitle(/^B241,/, undefined, { timeout: 3000 })).toBeInTheDocument();
    expect(sent("GET", "/api/books").some((r) => Number(r.query.get("offset")) >= PAGE_SIZE)).toBe(true);
  });

  it("shows the rows at the window's position when a tab comes back, even if the window moved while it was hidden", async () => {
    // Deep in Books, then Authors: the window goes to the top (the router does
    // that on a new page) while Books is hidden. Clicking Books again finds the
    // window already at the top, so no scroll event tells the grid it moved.
    setup();
    await screen.findByTitle(/^B1,/);
    await scrollTo(GRID_TOP + 40 * ROW_H);
    await screen.findByTitle(/^B241,/, undefined, { timeout: 3000 });
    await tab("Authors");
    await scrollTo(0); // the router's scroll to the top of a new page
    await screen.findByText("Author 1");
    await tab("Books");
    expect(await screen.findByTitle(/^B1,/)).toBeInTheDocument();
    expect(tileOf("B241")).toBeNull();
  });

  it("does not build a dropped tab again when the old filter comes back on another tab", async () => {
    setup();
    await screen.findByTitle(/^B1,/);
    await tab("Authors");
    await screen.findByText("Author 1");
    const box = screen.getByRole("searchbox", { name: "Search the library" });
    fireEvent.change(box, { target: { value: "B7" } });
    await screen.findByText("No author matches");
    const asked = bookRequests();
    fireEvent.change(box, { target: { value: "" } });
    await screen.findByText("Author 1");
    // Not even hidden: Books' toolbar is not in the page.
    expect(screen.queryByRole("button", { name: "Select", hidden: true })).toBeNull();
    expect(bookRequests()).toBe(asked);
  });

  it("asks again on return for books that changed while the tab was hidden", async () => {
    const { qc } = setup();
    await screen.findByTitle(/^B1,/);
    await tab("Authors");
    await screen.findByText("Author 1");
    const asked = bookRequests();
    await act(() => qc.invalidateQueries({ queryKey: ["books"] })); // as a live update does
    expect(bookRequests()).toBe(asked); // not while hidden
    await tab("Books");
    await waitFor(() => expect(bookRequests()).toBeGreaterThan(asked));
  });

  it("ends a selection when Books is hidden", async () => {
    setup();
    await screen.findByTitle(/^B1,/);
    fireEvent.click(screen.getByRole("button", { name: "Select" }));
    fireEvent.click(tileOf("B1")!);
    expect(screen.getByRole("toolbar", { name: "Selected books" })).toHaveTextContent("1 selected");

    await tab("Authors");
    await screen.findByText("Author 1");
    await tab("Books");
    expect(screen.queryByRole("toolbar", { name: "Selected books" })).toBeNull();
    expect(screen.getByRole("button", { name: "Select" })).toHaveAttribute("aria-pressed", "false");
  });

  it("closes an open popover when Books is hidden without a click (Back, a keyboard shortcut)", async () => {
    const { router } = setup();
    await screen.findByTitle(/^B1,/);
    fireEvent.click(screen.getByRole("button", { name: /Filters/ }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    await act(() => router.navigate("/library/authors"));
    await screen.findByText("Author 1");
    await act(() => router.navigate("/library"));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByRole("button", { name: /Filters/ })).toHaveAttribute("aria-expanded", "false");
  });

  it("drops a hidden tab whose filter changed, and shows the new results", async () => {
    setup();
    await screen.findByTitle(/^B1,/);
    const first = tileOf("B1")!;
    await tab("Authors");
    await screen.findByText("Author 1");

    // A search typed on Authors is a different list of books.
    fireEvent.change(screen.getByRole("searchbox", { name: "Search the library" }), { target: { value: "B7" } });
    await screen.findByText("No author matches");
    expect(first.isConnected).toBe(false);

    await tab("Books");
    expect(await screen.findByTitle(/^B7,/)).toBeInTheDocument();
    expect(tileOf("B1")).toBeNull();
  });
});
