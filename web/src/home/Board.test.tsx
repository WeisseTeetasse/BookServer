// Arranging the board (docs/widgets.md): S / M / L widths, arrow keys move a tile, Shift + left/right change its width, remove, Esc leaves, the tray adds widgets.
import { useState } from "react";
import { act, screen, within } from "@testing-library/react";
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
    };
    return <Board layout={layout} arranging={arranging} setArranging={setArranging} />;
  }
  renderAt(<Harness />);
  return {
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
