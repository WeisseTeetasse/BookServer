// Arranging the board (docs/widgets.md): S / M / L widths, arrow keys move a tile, Shift + left/right change its width, remove, Esc leaves, the tray adds widgets.
import { useState } from "react";
import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Board } from "./Board";
import type { HomeLayoutApi, LayoutItem } from "./layout";
import { serve } from "../test/http";
import { renderAt } from "../test/render";

const START: LayoutItem[] = [
  { id: "g", type: "goals", w: 4, h: 4, opts: {} },
  { id: "s", type: "streak", w: 8, h: 4, opts: {} },
  { id: "r", type: "review", w: 4, h: 4, opts: {} },
];

// These tests are about the tiles, not what is in them: their data stays loading.
const loading = () => new Promise<Response>(() => {});

function setup(items = START) {
  serve({
    "GET /api/hardcover/goals": loading,
    "GET /api/home/streak": loading,
    "GET /api/home/stats": loading,
    "GET /api/home/hardcover-lists": loading,
    "GET /api/home/hardcover-list": loading,
    "GET /api/review": loading,
    "GET /api/books": loading,
  });
  const saves = vi.fn<(next: LayoutItem[], persist?: boolean) => void>();
  let current = items;
  let arrangingNow = true;
  function Harness() {
    const [list, setList] = useState(items);
    const [arranging, setArranging] = useState(true);
    current = list;
    arrangingNow = arranging;
    const layout: HomeLayoutApi = {
      items: list,
      set: (next, persist = false) => {
        saves(next, persist);
        setList(next);
      },
      reset: () => {},
      saveState: "saved",
      retry: () => {},
      discard: () => {},
    };
    return <Board layout={layout} arranging={arranging} setArranging={setArranging} />;
  }
  const view = renderAt(<Harness />);
  return {
    unmount: view.unmount,
    user: userEvent.setup(),
    saves,
    order: () => current.map((i) => i.id),
    width: (id: string) => current.find((i) => i.id === id)?.w,
    arranging: () => arrangingNow,
    lastSave: () => saves.mock.calls.at(-1),
  };
}

const tools = (name: string) => screen.getByRole("button", { name: `Move ${name}` }).closest(".w-tools") as HTMLElement;

describe("arranging the board", () => {
  it("sets a tile to small, medium or large from its toolbar and saves", async () => {
    const t = setup();
    const goal = tools("Reading goal");
    expect(within(goal).getByRole("button", { name: "Small width" })).toHaveAttribute("aria-pressed", "true");
    await t.user.click(within(goal).getByRole("button", { name: "Large width" }));
    expect(t.width("g")).toBe(12);
    expect(t.lastSave()![1]).toBe(true);
    expect(within(tools("Reading goal")).getByRole("button", { name: "Large width" })).toHaveAttribute("aria-pressed", "true");
    await t.user.click(within(tools("Reading goal")).getByRole("button", { name: "Medium width" }));
    expect(t.width("g")).toBe(8);
    // Still one row tall.
    expect(t.lastSave()![0].find((i) => i.id === "g")!.h).toBe(4);
  });

  it("moves a tile with the arrow keys on its grip and saves the new order", async () => {
    const t = setup();
    screen.getByRole("button", { name: "Move Reading goal" }).focus();
    await t.user.keyboard("{ArrowRight}");
    expect(t.order()).toEqual(["s", "g", "r"]);
    expect(t.lastSave()![1]).toBe(true);
    await t.user.keyboard("{ArrowDown}");
    expect(t.order()).toEqual(["s", "r", "g"]);
    await t.user.keyboard("{ArrowUp}{ArrowLeft}");
    expect(t.order()).toEqual(["g", "s", "r"]);
  });

  it("does nothing when a tile is already first or last", async () => {
    const t = setup();
    screen.getByRole("button", { name: "Move Reading goal" }).focus();
    await t.user.keyboard("{ArrowLeft}");
    expect(t.order()).toEqual(["g", "s", "r"]);
    expect(t.saves).not.toHaveBeenCalled();
  });

  it("changes the width one step with Shift + left/right, between small and large", async () => {
    const t = setup();
    screen.getByRole("button", { name: "Move Reading goal" }).focus();
    await t.user.keyboard("{Shift>}{ArrowRight}{/Shift}");
    expect(t.width("g")).toBe(8);
    await t.user.keyboard("{Shift>}{ArrowRight}{ArrowRight}{/Shift}");
    expect(t.width("g")).toBe(12);
    await t.user.keyboard("{Shift>}{ArrowLeft}{ArrowLeft}{ArrowLeft}{/Shift}");
    expect(t.width("g")).toBe(4);
    expect(t.order()).toEqual(["g", "s", "r"]);
  });

  it("removes a tile with its button or the Delete key", async () => {
    const t = setup();
    await t.user.click(within(tools("Reading streak")).getByRole("button", { name: "Remove Reading streak" }));
    expect(t.order()).toEqual(["g", "r"]);
    expect(t.lastSave()![1]).toBe(true);
    screen.getByRole("button", { name: "Move Reading goal" }).focus();
    await t.user.keyboard("{Delete}");
    expect(t.order()).toEqual(["r"]);
  });

  it("leaves arranging with Esc", async () => {
    const t = setup();
    expect(t.arranging()).toBe(true);
    await t.user.keyboard("{Escape}");
    expect(t.arranging()).toBe(false);
  });

  it("offers in the tray only widgets that may still be added, and adds one at the end", async () => {
    const t = setup();
    const tray = document.querySelector(".arrange-tray") as HTMLElement;
    const names = within(tray).getAllByRole("button").map((b) => b.querySelector("b")?.textContent).filter(Boolean);
    expect(names).not.toContain("Reading goal"); // single-use and already on the board
    expect(names).toContain("Hardcover list"); // several allowed
    expect(names).toContain("Stats");
    const add = within(tray).getAllByRole("button").find((b) => b.querySelector("b")?.textContent === "Stats")!;
    add.focus();
    await t.user.keyboard("{Enter}");
    const added = t.lastSave()![0].at(-1)!;
    expect(added.type).toBe("stats");
    expect([4, 8, 12]).toContain(added.w);
    expect(added.h).toBe(4);
    expect(t.lastSave()![1]).toBe(true);
  });
});

const tileSpans = () =>
  [...document.querySelectorAll<HTMLElement>("[data-wid]")].map((el) => [el.dataset.wid, el.style.getPropertyValue("--w")]);

describe("rows on the board", () => {
  // jsdom lays nothing out: give the board the width of a large window (12 columns).
  beforeEach(() => void vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(1800));
  afterEach(() => void vi.restoreAllMocks());

  it("draws two medium widgets as halves of one row", () => {
    setup([
      { id: "a", type: "goals", w: 8, h: 4, opts: {} },
      { id: "b", type: "streak", w: 8, h: 4, opts: {} },
    ]);
    expect(tileSpans()).toEqual([
      ["a", "6"],
      ["b", "6"],
    ]);
  });

  it("draws tiles in packed order but leaves the stored order and widths alone", () => {
    const t = setup([
      { id: "a", type: "goals", w: 4, h: 4, opts: {} },
      { id: "b", type: "streak", w: 12, h: 4, opts: {} },
      { id: "c", type: "review", w: 8, h: 4, opts: {} },
    ]);
    expect(tileSpans()).toEqual([
      ["a", "4"],
      ["c", "8"],
      ["b", "12"],
    ]);
    expect(t.order()).toEqual(["a", "b", "c"]);
    expect(t.saves).not.toHaveBeenCalled();
  });

  it("gives small Stats the space its figures need, and follows the window", () => {
    const resized: (() => void)[] = [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          resized.push(cb);
        }
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );
    try {
      setup([
        { id: "a", type: "hclist", w: 8, h: 4, opts: {} },
        { id: "b", type: "stats", w: 4, h: 4, opts: {} },
      ]);
      // jsdom has no gaps: 880 px is 6 of the 150 px columns.
      expect(tileSpans()).toEqual([
        ["a", "6"],
        ["b", "6"],
      ]);
      // Still 12 columns, but narrower ones (110 px).
      vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(1320);
      act(() => resized.forEach((cb) => cb()));
      expect(tileSpans()).toEqual([
        ["a", "4"],
        ["b", "8"],
      ]);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("leaves small Stats at a third when only four figures are picked", () => {
    setup([
      { id: "a", type: "hclist", w: 8, h: 4, opts: {} },
      { id: "b", type: "stats", w: 4, h: 4, opts: { finish: false, author: false } },
    ]);
    expect(tileSpans()).toEqual([
      ["a", "8"],
      ["b", "4"],
    ]);
  });
});

describe("a widget's Max books setting", () => {
  it("is saved when the field is left or Enter is pressed, kept within 200, and removed when emptied", async () => {
    const t = setup([{ id: "n", type: "recent", w: 8, h: 4, opts: {} }]);
    await t.user.click(screen.getByRole("button", { name: "Settings for Recently added" }));
    const field = within(screen.getByRole("dialog")).getByLabelText("Max books");
    const saved = () => t.saves.mock.calls.filter((c) => c[1]).map((c) => c[0][0].opts?.max);
    await t.user.type(field, "6");
    expect(saved()).toEqual([]); // not on every key
    await t.user.tab();
    expect(saved()).toEqual([6]);
    await t.user.clear(field);
    await t.user.type(field, "999{Enter}");
    expect(saved()).toEqual([6, 200]);
    await t.user.clear(field);
    await t.user.tab();
    expect(saved()).toEqual([6, 200, undefined]);
  });
});

// BS-59: a drag the browser cancels (pointercancel: a system gesture, a call)
// is not a drop. Nothing is removed or saved, the board goes back to how it
// was, and only the pointer that started a gesture can move or end it.
describe("cancelled drags", () => {
  let under: Element | null = null;
  beforeEach(() => {
    under = null;
    (document as { elementFromPoint?: unknown }).elementFromPoint = () => under;
    Element.prototype.animate ??= (() => ({})) as unknown as Element["animate"]; // jsdom has no Web Animations
  });
  afterEach(() => {
    delete (document as { elementFromPoint?: unknown }).elementFromPoint;
  });

  const tile = (id: string) => document.querySelector(`.board > [data-wid="${id}"]`) as HTMLElement;
  const tray = () => document.querySelector(".arrange-tray") as HTMLElement;
  const trayItem = (name: string) => within(tray()).getByText(name).closest("button") as HTMLElement;
  const down = (el: Element, pointerId = 1) => fireEvent.pointerDown(el, { pointerId, button: 0, clientX: 100, clientY: 100 });
  const move = (pointerId = 1, x = 140, y = 140) =>
    act(() => {
      window.dispatchEvent(new PointerEvent("pointermove", { pointerId, clientX: x, clientY: y }));
    });
  const up = (pointerId = 1) =>
    act(() => {
      window.dispatchEvent(new PointerEvent("pointerup", { pointerId, clientX: 140, clientY: 140 }));
    });
  const cancel = (pointerId = 1) =>
    act(() => {
      window.dispatchEvent(new PointerEvent("pointercancel", { pointerId }));
    });
  const persisted = (t: ReturnType<typeof setup>) => t.saves.mock.calls.filter((c) => c[1]);

  it("over the tray: the widget stays and nothing is saved", async () => {
    const t = setup();
    down(tile("s"));
    under = tray();
    await move();
    expect(document.body).toHaveClass("home-dragging");
    expect(tray()).toHaveClass("over");
    await cancel();
    expect(t.order()).toEqual(["g", "s", "r"]);
    expect(persisted(t)).toHaveLength(0);
    expect(document.body).not.toHaveClass("home-dragging");
    expect(document.querySelector(".w-ghost")).toBeNull();
  });

  it("a finger on a tile scrolls the page; only its grip picks the tile up", async () => {
    const t = setup();
    const touch = (el: Element) => fireEvent.pointerDown(el, { pointerId: 1, pointerType: "touch", button: 0, clientX: 100, clientY: 100 });
    touch(tile("s"));
    await move();
    expect(document.body).not.toHaveClass("home-dragging");
    await up();
    touch(tile("s").querySelector(".w-grip")!);
    await move();
    expect(document.body).toHaveClass("home-dragging");
    await cancel();
    expect(t.saves.mock.calls.filter((c) => c[1])).toHaveLength(0);
  });

  it("a tile dropped in a new place stays there and the order is saved", async () => {
    const t = setup();
    down(tile("g"));
    under = tile("r");
    await move();
    expect(persisted(t)).toHaveLength(0); // nothing is saved while dragging
    await up();
    expect(t.order()).toEqual(["s", "r", "g"]);
    expect(persisted(t).map((c) => c[0].map((i) => i.id))).toEqual([["s", "r", "g"]]);
    expect(document.body).not.toHaveClass("home-dragging");
  });

  it("after moving over other tiles: the old order comes back, unsaved", async () => {
    const t = setup();
    down(tile("g"));
    under = tile("r");
    await move();
    expect(t.order()).toEqual(["s", "r", "g"]); // reordered live while dragging
    await cancel();
    expect(t.order()).toEqual(["g", "s", "r"]);
    expect(persisted(t)).toHaveLength(0);
  });

  it("a widget dragged up from the tray goes away again", async () => {
    const t = setup();
    down(trayItem("Stats"));
    under = null;
    await move();
    expect(t.order()).toHaveLength(4);
    await cancel();
    expect(t.order()).toEqual(["g", "s", "r"]);
    expect(persisted(t)).toHaveLength(0);
  });

  it("other pointers neither move nor end a drag; its own pointer does", async () => {
    const t = setup();
    down(tile("s"));
    await move();
    under = tray();
    await up(2);
    await cancel(2);
    expect(document.body).toHaveClass("home-dragging");
    await up(1);
    expect(t.order()).toEqual(["g", "r"]); // dropped on the tray by the pointer that holds it
    expect(persisted(t)).toHaveLength(1);
  });

  it("cancelled before it became a drag: no click, and a later pointer starts nothing", async () => {
    const t = setup();
    down(trayItem("Stats"));
    await cancel();
    await move(1);
    await up(1);
    await move(2);
    await up(2);
    expect(t.order()).toEqual(["g", "s", "r"]);
    expect(t.saves).not.toHaveBeenCalled();
    // A click still adds.
    down(trayItem("Stats"), 3);
    await up(4); // another pointer lets go: not this click
    expect(t.saves).not.toHaveBeenCalled();
    await up(3);
    expect(t.order()).toHaveLength(4);
  });

  it("leaving the page mid-drag cleans up and saves nothing", async () => {
    const t = setup();
    down(tile("s"));
    under = tray();
    await move();
    t.unmount();
    expect(document.body).not.toHaveClass("home-dragging");
    await up(1);
    expect(persisted(t)).toHaveLength(0);
  });
});
