// The Authors and Series tabs on the shared virtualized grid: only the cards
// on screen are in the page, the last one can be scrolled to, Back finds the
// same place, and nothing found shows the empty state instead of a grid.
//
// jsdom lays nothing out, so the test stands in for the browser's layout:
// the grid starts GRID_TOP px down the page and every rendered row measures
// ROW_H px (cards plus the gap under them). The window is jsdom's 1024 x 768,
// which fits 4 columns of at least 200 px.
import { act, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LibraryPage } from "./LibraryPage";
import { resetGridMemory } from "./VirtualGrid";
import type { AuthorSummary, SeriesSummary } from "../api/library";
import { json, serve, type Req } from "../test/http";
import { renderAt } from "../test/render";

const ROW_H = 300;
const COLS = 4;
let gridTop = 300;

const authors = (n: number): AuthorSummary[] =>
  Array.from({ length: n }, (_, i) => ({
    id: i + 1,
    name: `Author ${i + 1}`,
    sortName: `Author ${i + 1}`,
    bookCount: 2,
    readCount: 1,
    covers: [],
  }));

const series = (n: number): SeriesSummary[] =>
  Array.from({ length: n }, (_, i) => ({
    id: i + 1,
    name: `Series ${i + 1}`,
    bookCount: 3,
    readCount: 1,
    authors: [{ id: 1, name: "Ada Example" }],
    covers: [],
  }));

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

/** Resize observers the page made, to report a size change to the ones watching an element. */
let observers: { cb: ResizeObserverCallback; els: Set<Element> }[] = [];
class FakeResizeObserver {
  private o: { cb: ResizeObserverCallback; els: Set<Element> };
  constructor(cb: ResizeObserverCallback) {
    this.o = { cb, els: new Set() };
    observers.push(this.o);
  }
  observe(el: Element) {
    this.o.els.add(el);
  }
  unobserve(el: Element) {
    this.o.els.delete(el);
  }
  disconnect() {
    this.o.els.clear();
    observers = observers.filter((x) => x !== this.o);
  }
  takeRecords() {
    return [];
  }
}
function resized(el: Element) {
  for (const o of [...observers]) if (o.els.has(el)) o.cb([], o as unknown as ResizeObserver);
}

const rect = Element.prototype.getBoundingClientRect;
beforeEach(() => {
  gridTop = 300;
  resetGridMemory();
  setScroll(0);
  observers = [];
  vi.stubGlobal("ResizeObserver", FakeResizeObserver);
  Element.prototype.getBoundingClientRect = function (this: Element) {
    if (this.classList.contains("grid-v")) {
      const top = gridTop - window.scrollY;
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

function setup(tab: "authors" | "series", list: { authors?: AuthorSummary[]; series?: SeriesSummary[] }, url = `/library/${tab}`) {
  serve({
    "GET /api/library/counts": { total: 0, status: { want: 0, reading: 0, read: 0, dnf: 0 } },
    "GET /api/authors": (r: Req) => json({ items: r.query.get("q") ? [] : (list.authors ?? []) }),
    "GET /api/series": (r: Req) => json({ items: r.query.get("q") ? [] : (list.series ?? []) }),
  });
  return renderAt(<LibraryPage tab={tab} />, { url, path: `/library/${tab}` });
}

const cards = () => document.querySelectorAll(".grid-v .group");
const grid = () => document.querySelector<HTMLElement>(".grid-v")!;
/** Scroll position that puts the row holding author/series number `n` (from 1) at the top of the window. */
const rowOf = (n: number) => gridTop + Math.floor((n - 1) / COLS) * ROW_H;

describe("Authors tab on the virtualized grid", () => {
  it("renders only the cards on screen, at the top and deep down", async () => {
    setup("authors", { authors: authors(1500) });
    expect(await screen.findByText("Author 1")).toBeInTheDocument();
    expect(screen.getByText("1,500 authors")).toBeInTheDocument();
    // 768 px of window over 300 px rows is at most 4 rows, plus 3 rows of overscan on each side.
    const max = (4 + 3 + 3) * COLS;
    expect(cards().length).toBeGreaterThan(0);
    expect(cards().length).toBeLessThanOrEqual(max);
    await scrollTo(rowOf(800));
    expect(screen.getByText("Author 800")).toBeInTheDocument();
    expect(screen.queryByText("Author 1")).not.toBeInTheDocument();
    expect(cards().length).toBeLessThanOrEqual(max);
  });

  it("is as tall as all rows at their measured height, and reaches the last author", async () => {
    setup("authors", { authors: authors(1500) });
    await screen.findByText("Author 1");
    expect(grid().style.height).toBe(`${(1500 / COLS) * ROW_H}px`);
    await scrollTo(gridTop + (1500 / COLS) * ROW_H - window.innerHeight);
    expect(screen.getByText("Author 1500")).toBeInTheDocument();
  });

  it("finds the same place again on Back from an author deep in the list", async () => {
    const { router } = setup("authors", { authors: authors(1500) });
    await screen.findByText("Author 1");
    await scrollTo(rowOf(1201));
    const height = grid().style.height;
    fireEvent.click(screen.getByText("Author 1201"));
    expect(await screen.findByTestId("elsewhere")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/authors/1201");
    // The browser puts the scroll position back (the router's ScrollRestoration
    // does, in the app); the grid must draw that part of the list from its
    // first render, at its full height, without waiting for a scroll event.
    await act(() => router.navigate(-1));
    expect(screen.getByText("Author 1201")).toBeInTheDocument();
    expect(grid().style.height).toBe(height);
    expect(cards().length).toBeLessThanOrEqual((4 + 3 + 3) * COLS);
  });

  it("follows the grid down when the toolbar above it wraps", async () => {
    setup("authors", { authors: authors(1500) });
    await screen.findByText("Author 1");
    await scrollTo(rowOf(1201));
    expect(screen.queryByText("Author 1173")).not.toBeInTheDocument();
    // The bar grows a second line: the grid now starts 2,000 px further down,
    // so the same scroll position shows rows that are 2,000 px higher up the list.
    gridTop += 2000;
    await act(async () => resized(document.querySelector(".lib-bar")!));
    expect(screen.getByText("Author 1173")).toBeInTheDocument();
  });

  it("shows the empty state and no grid when nothing matches", async () => {
    setup("authors", { authors: authors(50) }, "/library/authors?q=zzz");
    expect(await screen.findByText("No author matches")).toBeInTheDocument();
    expect(document.querySelector(".grid-v")).toBeNull();
  });

  it("says when there are no authors at all", async () => {
    setup("authors", { authors: [] });
    expect(await screen.findByText("No authors yet")).toBeInTheDocument();
    expect(document.querySelector(".grid-v")).toBeNull();
  });
});

describe("Series tab on the virtualized grid", () => {
  it("renders only the cards on screen and reaches the last series", async () => {
    setup("series", { series: series(1000) });
    expect(await screen.findByText("Series 1")).toBeInTheDocument();
    expect(cards().length).toBeLessThanOrEqual((4 + 3 + 3) * COLS);
    await scrollTo(gridTop + (1000 / COLS) * ROW_H - window.innerHeight);
    expect(screen.getByText("Series 1000")).toBeInTheDocument();
    expect(screen.queryByText("Series 1")).not.toBeInTheDocument();
  });

  it("shows the empty state when nothing matches", async () => {
    setup("series", { series: series(10) }, "/library/series?q=zzz");
    expect(await screen.findByText("No series matches")).toBeInTheDocument();
    expect(document.querySelector(".grid-v")).toBeNull();
  });
});
