// Stats widget: the figures GET /home/stats computed, one tile each, with the number of a bar, the ring or an author on hover.
import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ComponentType } from "react";
import type { ReadingStats } from "../../api/home";
import { renderAt } from "../../test/render";
import { serve } from "../../test/http";
import { widgetDefs } from "../registry";
import type { WidgetOpts, WidgetProps } from "../types";

const months = Array.from({ length: 12 }, (_, i) => `2026-${String(i + 1).padStart(2, "0")}`);

const stats = (p: Partial<ReadingStats> = {}): ReadingStats => ({
  today: "2026-12-19",
  days: Array.from({ length: 30 }, (_, i) => ({
    day: new Date(Date.UTC(2026, 10, 20 + i)).toISOString().slice(0, 10),
    pages: i === 1 ? 54 : 0,
    minutes: 0,
    books: 0,
  })),
  pagesPerDay: 25.9,
  booksPerMonth: months.map((month, i) => ({ month, books: i === 7 ? 1 : 3 })),
  year: 2026,
  yearBooks: 36,
  yearPages: 18915,
  yearMinutes: 11160,
  minutesPerDay: 31.4,
  minutesPerMonth: months.map((month, i) => ({ month, minutes: i === 2 ? 200 : 0 })),
  finishTime: {
    books: 36,
    averageDays: 16.2,
    fastestDays: 1,
    buckets: [
      { minDays: 1, maxDays: 7, books: 8 },
      { minDays: 8, maxDays: 14, books: 10 },
      { minDays: 15, maxDays: 21, books: 1 },
      { minDays: 22, maxDays: 28, books: 7 },
      { minDays: 29, maxDays: 42, books: 4 },
      { minDays: 43, books: 2 },
    ],
  },
  topAuthors: [
    { name: "Ada Example", books: 4, pages: 3115 },
    { name: "Ben Sample", books: 2, pages: 800 },
  ],
  ratingAverage: 3.4,
  ratingCount: 36,
  koboMinutes: 0,
  pace: {
    id: 1,
    metric: "book",
    goal: 40,
    progress: 36,
    startDate: "2026-01-01",
    endDate: "2027-01-01",
    description: "",
    state: "active",
    archived: false,
    expected: 38.6,
    ahead: -2.6,
    daysLeft: 13,
  },
  ...p,
});

async function show(data: ReadingStats, opts: WidgetOpts = {}, h = 4) {
  serve({ "GET /api/home/stats": data });
  const def = widgetDefs.stats;
  const C = def.Component as ComponentType<WidgetProps>;
  renderAt(<C id="w1" opts={{ ...def.defaults, ...opts }} setOpts={() => {}} size={{ w: 8, h, cols: 12 }} arranging={false} />);
  await screen.findAllByText(/.+/, { selector: ".st-label" });
}

const labels = () => [...document.querySelectorAll(".st-label")].map((e) => e.textContent);
const tileOf = (k: string) => document.querySelector<HTMLElement>(`[data-stat="${k}"]`)!;
const bars = (k: string) => tileOf(k).querySelectorAll(".st-bar");

describe("Stats", () => {
  it("shows six figures by default, the two wide charts on top, without This year", async () => {
    await show(stats());
    const rows = [...document.querySelectorAll(".st-row")].map((r) => [...r.querySelectorAll(".st-label")].map((e) => e.textContent));
    expect(rows).toEqual([
      ["Pages per day", "Books per month"],
      ["Pace against goal", "Reading time", "Finish time", "Top author"],
    ]);
  });

  it("shows only the figures that are picked", async () => {
    await show(stats(), { ppd: false, bpm: false, time: false, finish: false, author: false, year: true });
    expect(labels()).toEqual(["Pace against goal", "This year"]);
    expect(tileOf("year")).toHaveTextContent("36books in 2026 · 18,915 pages");
  });

  it("marks the tiles after the fourth as hidden in a small widget", async () => {
    await show(stats());
    expect([...document.querySelectorAll<HTMLElement>(".st-more")].map((e) => e.dataset.stat)).toEqual(["finish", "author"]);
    expect(document.querySelector(".st")).not.toHaveClass("odd");
  });

  it("shows every figure when it is given more than one row (phones, tablets)", async () => {
    await show(stats(), {}, 6);
    expect(document.querySelectorAll(".st-tile")).toHaveLength(6);
    expect(document.querySelector(".st-more")).toBeNull();
    expect(document.querySelector(".st")).toHaveClass("stacked");
    expect(document.querySelector(".st")).not.toHaveClass("odd");
  });

  it("lets the last of five figures take the whole third line there", async () => {
    await show(stats(), { author: false }, 6);
    expect(document.querySelector(".st-more")).toBeNull();
    expect(document.querySelector(".st")).toHaveClass("stacked", "odd");
  });

  it("does not stretch the last tile when five are picked: a small widget shows four", async () => {
    await show(stats(), { author: false });
    expect(document.querySelectorAll(".st-tile")).toHaveLength(5);
    expect(document.querySelectorAll(".st-more")).toHaveLength(1);
    expect(document.querySelector(".st")).not.toHaveClass("odd");
  });

  it("lets the last of three tiles take the whole second row", async () => {
    await show(stats(), { time: false, finish: false, author: false });
    expect(document.querySelectorAll(".st-tile")).toHaveLength(3);
    expect(document.querySelector(".st-more")).toBeNull();
    expect(document.querySelector(".st")).toHaveClass("odd");
  });

  it("puts only the number read in the pace ring, smaller the more digits it has", async () => {
    for (const [progress, size] of [[7, "38"], [36, "38"], [120, "31"], [1000, "22"]] as const) {
      const data = stats();
      await show({ ...data, pace: { ...data.pace!, progress, goal: 1200 } });
      const texts = document.querySelectorAll(".st-ring text");
      expect(texts).toHaveLength(1);
      expect(texts[0]).toHaveTextContent(progress.toLocaleString());
      expect(texts[0]).toHaveAttribute("font-size", size);
      cleanup();
    }
  });

  it("reads out each figure as the server worked it out", async () => {
    await show(stats());
    expect(within(tileOf("pace")).getByText("2.6 behind")).toBeInTheDocument();
    const table = [...tileOf("pace").querySelectorAll("dl > div")].map((e) => e.textContent);
    expect(table).toEqual(["To go4", "Days left13", "Due by today38.6"]);
    expect(tileOf("time")).toHaveTextContent("31 mina day · 186 h this year");
    expect(tileOf("finish")).toHaveTextContent("16 daysper book · fastest 1");
    expect(tileOf("author").querySelector(".st-fig")).toHaveTextContent("Ada Example4 books");
    expect([...tileOf("finish").querySelectorAll(".st-ticks span")].map((e) => e.textContent)).toEqual(["1w", "2w", "3w", "4w", "6w", "more"]);
  });

  it("puts a date under every seventh day", async () => {
    await show(stats());
    const ticks = [...tileOf("ppd").querySelectorAll(".st-ticks span")].map((e) => e.textContent);
    expect(ticks.flatMap((t, i) => (t ? [i] : []))).toEqual([0, 7, 14, 21, 28]);
    expect([ticks[7], ticks[21], ticks[28]]).toEqual(["27", "11", "18"]);
    expect(ticks[14]).toMatch(/Dec/);
  });

  it("shows the number of what is hovered, and nothing once the pointer leaves", async () => {
    await show(stats());
    const tip = (el: Element) => {
      fireEvent.pointerOver(el);
      return screen.getByRole("tooltip").textContent;
    };
    expect(tip(bars("bpm")[7])).toBe("1 book in August");
    expect(tip(bars("bpm")[8])).toBe("3 books in September");
    fireEvent.pointerOut(tileOf("bpm"), { relatedTarget: document.body });
    expect(screen.queryByRole("tooltip")).toBeNull();

    const check = (el: Element, want: string | RegExp) => {
      expect(tip(el)).toMatch(want);
      fireEvent.pointerOut(el, { relatedTarget: document.body });
    };
    check(bars("ppd")[1], /^54 pages Sat.*21/);
    check(bars("time")[2], /^3 h 20 min in March$/);
    check(bars("finish")[0], /^8 books took up to a week$/);
    check(bars("finish")[2], /^1 book took 2 to 3 weeks$/);
    check(bars("finish")[5], /^2 books took over 6 weeks$/);
    check(tileOf("pace").querySelector(".st-ring .st-ring-num")!, /^36 of 40 38\.6 due by today$/);
    check(tileOf("author").querySelector("li")!, /^4 books Ada Example, 3,115 pages$/);
  });

  it("makes nothing up while there is no reading time, goal or finished book", async () => {
    await show(
      stats({
        yearMinutes: 0,
        minutesPerDay: 0,
        minutesPerMonth: months.map((month) => ({ month, minutes: 0 })),
        finishTime: { books: 0, buckets: [{ minDays: 1, maxDays: 7, books: 0 }, { minDays: 43, books: 0 }] },
        topAuthors: [],
        pace: undefined,
      }),
    );
    for (const k of ["time", "finish", "author", "pace"]) expect(tileOf(k).querySelector(".st-fig b"), k).toHaveTextContent(/^–$/);
    expect(bars("time")).toHaveLength(12);
    for (const i of tileOf("time").querySelectorAll<HTMLElement>(".st-bar i")) expect(i.style.height).toBe("0px");
  });

  it("is not called behind once the goal is reached", async () => {
    await show(stats({ pace: { ...stats().pace!, progress: 41, ahead: 2.4 } }));
    expect(within(tileOf("pace")).getByText("Goal reached")).toBeInTheDocument();
    expect(tileOf("pace").querySelector(".behind")).toBeNull();
    expect(tileOf("pace").querySelector("dl")).toHaveTextContent("To go0");
  });
});
