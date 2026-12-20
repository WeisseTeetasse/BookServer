// The cover grid against a fake server: shift-click ranges over pages that
// are not loaded, drag to reorder in either order, and a later page that fails.
import { useEffect, useState } from "react";
import { act, createEvent, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { CoverGrid } from "./CoverGrid";
import { Failures } from "../components/Failures";
import { useSelection, type Selection } from "./selection";
import { PAGE_SIZE, type BookFilter } from "../api/library";
import { apiError, deferred, json, sent, serve, type Req } from "../test/http";
import { book, page } from "../test/data";
import { renderAt } from "../test/render";

/** Books 1..n, titled "B<id>", served in pages like the real list. */
function books(n: number, fail?: (offset: number) => boolean) {
  const all = Array.from({ length: n }, (_, i) => book({ id: i + 1, title: `B${i + 1}` }));
  return (r: Req) => {
    const offset = Number(r.query.get("offset") ?? 0);
    const limit = Number(r.query.get("limit") ?? PAGE_SIZE);
    if (fail?.(offset)) return apiError(500, "disk on fire");
    const list = r.query.get("order") === "desc" ? [...all].reverse() : all;
    return json(page(list.slice(offset, offset + limit), n, offset));
  };
}

const tile = (title: string) => screen.getByTitle(new RegExp(`^${title},`));

let sel: Selection;
function Grid({ filter, selecting, reorder }: { filter: BookFilter; selecting?: boolean; reorder?: (ids: number[], before?: number) => void }) {
  const s = useSelection();
  sel = s;
  useEffect(() => {
    if (selecting) s.start();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return <CoverGrid filter={filter} select={selecting ? s : undefined} reorder={reorder} />;
}

const drag = () => ({ dataTransfer: { setData() {}, setDragImage() {}, effectAllowed: "" } });

/** jsdom's drag events carry no position: set clientX by hand. */
function fireAt(type: "dragOver" | "drop", el: HTMLElement, clientX: number) {
  const ev = createEvent[type](el, drag());
  Object.defineProperty(ev, "clientX", { value: clientX });
  fireEvent(el, ev);
}

/** Drops `from` on the left (before) or right (after) half of `on`. Tiles measure 0 wide in jsdom, so x 0 is left and x 1 is right. */
function dragOnto(from: string, on: string, side: "before" | "after") {
  fireEvent.dragStart(tile(from), drag());
  fireAt("dragOver", tile(on), side === "after" ? 1 : 0);
  fireAt("drop", tile(on), side === "after" ? 1 : 0);
}

let innerHeight: number;
beforeEach(() => {
  innerHeight = window.innerHeight;
});
afterEach(() => {
  Object.defineProperty(window, "innerHeight", { value: innerHeight, configurable: true });
});

describe("CoverGrid shift-click (BS-39)", () => {
  it("picks every book of a range that spans several pages", async () => {
    serve({ "GET /api/books": books(300) });
    renderAt(<Grid filter={{ sort: "added" }} selecting />);
    fireEvent.click(await screen.findByTitle(/^B1,/));
    expect([...sel.ids]).toEqual([1]);
    const last = 299;
    await act(async () => {
      // The grid only renders what is on screen; reach the handler of a far tile
      // by making the window tall enough to show the whole list.
      Object.defineProperty(window, "innerHeight", { value: 1_000_000, configurable: true });
      window.dispatchEvent(new Event("resize"));
    });
    const far = await screen.findByTitle(new RegExp(`^B${last + 1},`), undefined, { timeout: 3000 });
    fireEvent.click(far, { shiftKey: true });
    await waitFor(() => expect(sel.ids.size).toBe(300));
  });

  it("loads a page that is missing from the cache before picking the range", async () => {
    serve({ "GET /api/books": books(300) });
    const { qc } = renderAt(<Grid filter={{ sort: "added" }} selecting />);
    fireEvent.click(await screen.findByTitle(/^B1,/));
    await act(async () => {
      Object.defineProperty(window, "innerHeight", { value: 1_000_000, configurable: true });
      window.dispatchEvent(new Event("resize"));
    });
    const far = await screen.findByTitle(/^B300,/, undefined, { timeout: 3000 });
    // The middle page drops out of the cache (as after a while off screen).
    qc.removeQueries({ queryKey: ["books", "list", { sort: "added", offset: PAGE_SIZE, limit: PAGE_SIZE }] });
    const before = sent("GET", "/api/books").filter((r) => r.query.get("offset") === String(PAGE_SIZE)).length;
    fireEvent.click(far, { shiftKey: true });
    await waitFor(() => expect(sel.ids.size).toBe(300));
    expect(sent("GET", "/api/books").filter((r) => r.query.get("offset") === String(PAGE_SIZE)).length).toBeGreaterThan(before);
  });
});

describe("CoverGrid reorder (BS-40, BS-41)", () => {
  // The shelf's own order is A B C D (ids 1-4). The server's "before" is
  // always in that order, whatever order the screen shows.
  it("ascending: dropping A after D puts it at the end, before C puts it before C", async () => {
    serve({ "GET /api/books": books(4) });
    const reorder = vi.fn();
    renderAt(<Grid filter={{ shelfId: 3, sort: "shelf", order: "asc" }} reorder={reorder} />);
    await screen.findByTitle(/^B4,/);
    dragOnto("B1", "B4", "after");
    await waitFor(() => expect(reorder).toHaveBeenLastCalledWith([1], undefined));
    dragOnto("B1", "B3", "before");
    await waitFor(() => expect(reorder).toHaveBeenLastCalledWith([1], 3));
    dragOnto("B1", "B2", "after");
    await waitFor(() => expect(reorder).toHaveBeenLastCalledWith([1], 3));
  });

  it("descending (screen D C B A): A dropped after D goes before D on the shelf", async () => {
    serve({ "GET /api/books": books(4) });
    const reorder = vi.fn();
    renderAt(<Grid filter={{ shelfId: 3, sort: "shelf", order: "desc" }} reorder={reorder} />);
    await screen.findByTitle(/^B4,/);
    // Screen wants D A C B, which is B C A D on the shelf: A before D.
    dragOnto("B1", "B4", "after");
    await waitFor(() => expect(reorder).toHaveBeenLastCalledWith([1], 4));
    // Before D on screen (first place) is the end of the shelf.
    dragOnto("B1", "B4", "before");
    await waitFor(() => expect(reorder).toHaveBeenLastCalledWith([1], undefined));
    // Before B on screen (D C A B) is B C... no: shelf B A C D, so A before C.
    dragOnto("B1", "B2", "before");
    await waitFor(() => expect(reorder).toHaveBeenLastCalledWith([1], 3));
    // Dropping D after C (screen C D B A) is D before C on the shelf.
    dragOnto("B4", "B3", "after");
    await waitFor(() => expect(reorder).toHaveBeenLastCalledWith([4], 3));
  });

  it("loads a neighbour that is not in the cache instead of sending the books to the end", async () => {
    serve({ "GET /api/books": books(PAGE_SIZE + 5) });
    const reorder = vi.fn();
    const filter: BookFilter = { shelfId: 3, sort: "shelf", order: "asc" };
    const { qc } = renderAt(<Grid filter={filter} reorder={reorder} />);
    await screen.findByTitle(/^B1,/);
    await act(async () => {
      Object.defineProperty(window, "innerHeight", { value: 1_000_000, configurable: true });
      window.dispatchEvent(new Event("resize"));
    });
    await screen.findByTitle(new RegExp(`^B${PAGE_SIZE + 1},`), undefined, { timeout: 3000 });
    // The next page (the neighbour of the last book on page 0) leaves the cache.
    qc.removeQueries({ queryKey: ["books", "list", { ...filter, offset: PAGE_SIZE, limit: PAGE_SIZE }] });
    dragOnto("B1", `B${PAGE_SIZE}`, "after");
    await waitFor(() => expect(reorder).toHaveBeenCalledWith([1], PAGE_SIZE + 1));
  });

  it("does nothing when the neighbour can't be loaded", async () => {
    let failNext = false;
    serve({ "GET /api/books": books(PAGE_SIZE + 5, (o) => failNext && o === PAGE_SIZE) });
    const reorder = vi.fn();
    const filter: BookFilter = { shelfId: 3, sort: "shelf", order: "asc" };
    const { qc } = renderAt(<Grid filter={filter} reorder={reorder} />);
    await screen.findByTitle(/^B1,/);
    await act(async () => {
      Object.defineProperty(window, "innerHeight", { value: 1_000_000, configurable: true });
      window.dispatchEvent(new Event("resize"));
    });
    await screen.findByTitle(new RegExp(`^B${PAGE_SIZE + 1},`), undefined, { timeout: 3000 });
    failNext = true;
    qc.removeQueries({ queryKey: ["books", "list", { ...filter, offset: PAGE_SIZE, limit: PAGE_SIZE }] });
    dragOnto("B1", `B${PAGE_SIZE}`, "after");
    await waitFor(() => expect(sent("GET", "/api/books").some((r) => r.query.get("offset") === String(PAGE_SIZE))).toBe(true));
    await new Promise((r) => setTimeout(r, 50));
    expect(reorder).not.toHaveBeenCalled();
  });
});

describe("CoverGrid failed page (BS-50)", () => {
  it("says a later page failed and loads it again on Try again", async () => {
    let fail = true;
    serve({ "GET /api/books": books(PAGE_SIZE + 5, (o) => fail && o === PAGE_SIZE) });
    renderAt(<Grid filter={{ sort: "added" }} />);
    await screen.findByTitle(/^B1,/);
    await act(async () => {
      Object.defineProperty(window, "innerHeight", { value: 1_000_000, configurable: true });
      window.dispatchEvent(new Event("resize"));
    });
    const alerts = await screen.findAllByRole("alert", undefined, { timeout: 3000 });
    expect(alerts[0]).toHaveTextContent("Couldn’t load these books");
    fail = false;
    fireEvent.click(screen.getAllByRole("button", { name: "Try again" })[0]);
    await screen.findByTitle(new RegExp(`^B${PAGE_SIZE + 1},`), undefined, { timeout: 3000 });
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("CoverGrid: a range that loads late (pass 4, finding 12)", () => {
  /** Picks B1, then shift-clicks B300 while the middle page has to load; `answer` is that page. */
  async function pending() {
    const answer = deferred<Response>();
    const normal = books(300);
    let hold = false;
    serve({ "GET /api/books": (r) => (hold && r.query.get("offset") === String(PAGE_SIZE) ? answer.promise : normal(r)) });
    let change!: (f: BookFilter) => void;
    let hide!: () => void;
    function Page() {
      const [filter, setFilter] = useState<BookFilter>({ sort: "added" });
      const [on, setOn] = useState(true);
      const s = useSelection();
      sel = s;
      change = setFilter;
      hide = () => setOn(false);
      return (
        <>
          {on && <CoverGrid filter={filter} select={s} />}
          <Failures />
        </>
      );
    }
    const { qc } = renderAt(<Page />);
    await screen.findByTitle(/^B1,/);
    act(() => sel.start());
    fireEvent.click(tile("B1"));
    await act(async () => {
      Object.defineProperty(window, "innerHeight", { value: 1_000_000, configurable: true });
      window.dispatchEvent(new Event("resize"));
    });
    const far = await screen.findByTitle(/^B300,/, undefined, { timeout: 3000 });
    hold = true;
    qc.removeQueries({ queryKey: ["books", "list", { sort: "added", offset: PAGE_SIZE, limit: PAGE_SIZE }] });
    const n = sent("GET", "/api/books").length;
    fireEvent.click(far, { shiftKey: true });
    await waitFor(() => expect(sent("GET", "/api/books").length).toBeGreaterThan(n));
    return {
      change: (f: BookFilter) => act(() => change(f)),
      hide: () => act(() => hide()),
      load: async () => {
        hold = false;
        answer.resolve(json(page(Array.from({ length: PAGE_SIZE }, (_, i) => book({ id: PAGE_SIZE + i + 1 })), 300, PAGE_SIZE)));
        await act(() => new Promise((r) => setTimeout(r, 30)));
      },
      fail: async () => {
        hold = false;
        answer.resolve(apiError(500, "disk on fire"));
        await act(() => new Promise((r) => setTimeout(r, 30)));
      },
    };
  }

  it("is picked when nothing changed meanwhile", async () => {
    const p = await pending();
    expect([...sel.ids]).toEqual([1]);
    await p.load();
    expect(sel.ids.size).toBe(300);
  });

  it("does not refill a selection that was cleared", async () => {
    const p = await pending();
    act(() => sel.clear());
    await p.load();
    expect(sel.ids.size).toBe(0);
  });

  it("does not fill a new selection after the old one was stopped", async () => {
    const p = await pending();
    act(() => sel.stop());
    act(() => sel.start());
    await p.load();
    expect(sel.ids.size).toBe(0);
  });

  it("is dropped when the filter changed, also when it changed back", async () => {
    const p = await pending();
    p.change({ sort: "title" });
    p.change({ sort: "added" });
    await p.load();
    expect([...sel.ids]).toEqual([1]);
  });

  it("is dropped when the grid is gone", async () => {
    const p = await pending();
    p.hide();
    await p.load();
    expect([...sel.ids]).toEqual([1]);
  });

  it("says so when a page fails, picks nothing of it, and Try again picks the whole range", async () => {
    const p = await pending();
    await p.fail();
    const alert = (await screen.findAllByRole("alert")).find((a) => a.textContent?.includes("The range was not selected"))!;
    expect(alert).toHaveTextContent("Some of its books could not be loaded: disk on fire.");
    expect([...sel.ids]).toEqual([1]);
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(sel.ids.size).toBe(300));
  });

  it("a failure of a range no longer wanted is not reported", async () => {
    const p = await pending();
    act(() => sel.clear());
    await p.fail();
    expect(screen.queryByText("The range was not selected")).toBeNull();
  });
});
