// BS-58: search's "Show on home" / "Add to home" scrolls to the widget and
// flashes it once, for grid widgets (data-wid) and the bottom Library widget
// (data-wbottom) alike; a page left early cancels the search for it.
import { act, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { HomePage } from "./HomePage";
import { json, sent, serve } from "../test/http";
import { renderAt } from "../test/render";

vi.mock("../home/Vista", () => ({ Vista: () => null }));

const loading = () => new Promise<Response>(() => {});

function setup(items: { id: string; type: string; w: number; h: number }[]) {
  localStorage.clear();
  serve({
    "GET /api/prefs/web.home.layout": () => json({ key: "web.home.layout", value: { version: 3, items }, updatedAt: "2026-12-19T10:00:00Z" }),
    "PUT /api/prefs/web.home.layout": (r) => json({ key: "web.home.layout", value: (r.body as { value: unknown }).value, updatedAt: "2026-12-19T10:00:01Z" }),
    "GET /api/books": loading,
    "GET /api/library/counts": loading,
    "GET /api/hardcover/goals": loading,
  });
  const scrolled: Element[] = [];
  vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation(function (this: Element) {
    scrolled.push(this);
  });
  const view = renderAt(<HomePage />, { url: "/elsewhere", path: "*" });
  return { ...view, scrolled };
}

afterEach(() => vi.useRealTimers());

describe("showing a widget asked for by search", () => {
  it("scrolls to the Library widget below the grid and flashes it once", async () => {
    const { router, scrolled } = setup([{ id: "lib", type: "library", w: 12, h: 4 }]);
    await waitFor(() => expect(document.querySelector('[data-wbottom="lib"]')).not.toBeNull());
    await act(() => router.navigate("/", { state: { widget: "library", add: false } }));
    const el = document.querySelector('[data-wbottom="lib"]')!;
    await waitFor(() => expect(scrolled).toContain(el));
    expect(el).toHaveClass("w-flash");
    expect(scrolled.filter((x) => x === el)).toHaveLength(1);
  });

  it("adds the Library widget when it is missing, then scrolls to it", async () => {
    const { router, scrolled } = setup([{ id: "g", type: "goals", w: 4, h: 4 }]);
    await waitFor(() => expect(document.querySelector('[data-wid="g"]')).not.toBeNull());
    await act(() => router.navigate("/", { state: { widget: "library", add: true } }));
    await waitFor(() => expect(document.querySelector("[data-wbottom]")).not.toBeNull());
    const el = document.querySelector("[data-wbottom]")!;
    await waitFor(() => expect(scrolled).toContain(el));
    await waitFor(() => expect(sent("PUT", "/api/prefs/web.home.layout")).toHaveLength(1));
  });

  it("scrolls to a grid widget too", async () => {
    const { router, scrolled } = setup([{ id: "g", type: "goals", w: 4, h: 4 }]);
    await waitFor(() => expect(document.querySelector('[data-wid="g"]')).not.toBeNull());
    await act(() => router.navigate("/", { state: { widget: "goals", add: false } }));
    await waitFor(() => expect(scrolled).toContain(document.querySelector('[data-wid="g"]')));
  });

  it("stops looking when the page goes away first", async () => {
    const { router, scrolled, unmount } = setup([{ id: "lib", type: "library", w: 12, h: 4 }]);
    await waitFor(() => expect(document.querySelector('[data-wbottom="lib"]')).not.toBeNull());
    vi.useFakeTimers();
    await act(() => router.navigate("/", { state: { widget: "library", add: false } }));
    unmount();
    await act(async () => {
      vi.advanceTimersByTime(1000);
    });
    expect(scrolled).toHaveLength(0);
    expect(screen.queryByText("Library")).toBeNull();
  });
});
