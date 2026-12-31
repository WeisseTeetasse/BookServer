// "Looking back" on a Read book's page: the server's figures and days in the
// card, the highlights in it instead of below, a day's figures on mouse-over,
// tap and arrow keys, and what a book without days or highlights shows.
import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { BookStats } from "../api/bookpage";
import type { Highlight } from "../api/highlights";
import { renderAt } from "../test/render";
import { json, noAnswer, serve } from "../test/http";
import { fullBook } from "../test/data";
import { BookPage } from "./BookPage";
import { CARD_QUOTES } from "./LookBack";
import { barsOf, chapterName, WEEKS_FROM } from "./lookBars";

const Y = new Date().getFullYear();
const d = (day: number) => `${Y}-06-${String(day).padStart(2, "0")}`;
const back: NonNullable<BookStats["lookBack"]> = {
  timed: true,
  days: [
    { day: d(1), pages: 30, minutes: 60 },
    { day: d(2), pages: 60, minutes: 125 },
    { day: d(4), pages: 1, minutes: 1 },
  ],
  longestDay: { day: d(2), pages: 60, minutes: 125 },
  fastestDay: { day: d(1), pages: 30, minutes: 60 },
  pagesPerHour: 30,
  longestRun: { days: 2, from: d(1), to: d(2) },
};
const stats: BookStats = { status: "read", highlights: 0, startedAt: d(1), finishedAt: d(4), days: 4, minutesSpent: 186, accent: "#00786f", lookBack: back };
const quote = (id: number, p: Partial<Highlight> = {}) =>
  ({ id, kind: "highlight", text: `Quote ${id}`, bookId: 7, createdAt: `${d(2)}T12:00:00Z`, ...p }) as Highlight;

function show(s: BookStats, quotes: Highlight[] = [], status: "read" | "reading" = "read") {
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "GET /api/books/7":
        return json(fullBook({ id: 7, title: "Quiet Harbour", status }));
      case "GET /api/books/7/stats":
        return json({ ...s, status, highlights: quotes.length });
      case "GET /api/books/7/related":
        return json({});
      case "GET /api/books/7/up-next":
        return json({ on: false, available: false });
      case "GET /api/books/7/shelves":
        return json({ items: [] });
      case "GET /api/highlights":
        return json({ items: quotes, total: quotes.length });
    }
    return noAnswer(r);
  });
  return renderAt(<BookPage />, { url: "/books/7", path: "/books/:bookId" });
}
const card = async () => (await screen.findByText("Looking back")).closest("section")!;
const figures = (c: HTMLElement) => [...c.querySelectorAll(".lb-fig")].map((f) => [...f.children].map((x) => x.textContent).join("|"));
const week = (day: number) => new Date(Y, 5, day).toLocaleDateString("en-GB", { weekday: "short" });

describe("Looking back", () => {
  it("shows the figures and a bar for every day, the longest marked", async () => {
    show(stats);
    const c = await card();
    expect(figures(c)).toEqual([
      `Longest day|2 h 05|${week(2)} 2 Jun, 60 pages`,
      `Fastest day|30pages/h|${week(1)} 1 Jun, 30 pages`,
      "Longest run|2days in a row|1 Jun to 2 Jun",
    ]);
    const bars = [...c.querySelectorAll(".lb-bars i")];
    expect(bars.map((b) => b.querySelector("u")!.style.height)).toEqual(["48%", "100%", "0%", "6%"]);
    expect(bars.map((b) => b.className)).toEqual(["", "on", "", ""]);
    expect(c.style.getPropertyValue("--lb-hi")).toBe("#00786f");
  });

  it("shows a day's date, time and pages under the mouse, and nothing once it left", async () => {
    show(stats);
    const c = await card();
    const bars = c.querySelectorAll(".lb-bars i");
    const user = userEvent.setup();
    await user.hover(bars[1]);
    expect(c.querySelector(".lb-tip")).toHaveTextContent(`${week(2)} 2 Jun2 h 05 · 60 pages`);
    await user.hover(bars[2]);
    expect(c.querySelector(".lb-tip")).toHaveTextContent(`${week(3)} 3 JunNot read`);
    await user.hover(bars[3]);
    expect(c.querySelector(".lb-tip")).toHaveTextContent("1 min · 1 page");
    await user.unhover(c.querySelector(".lb-days")!);
    expect(c.querySelector(".lb-tip")).toBeNull();
  });

  it("keeps a tapped day until something else is touched", async () => {
    show(stats);
    const c = await card();
    const bar = c.querySelectorAll(".lb-bars i")[0];
    const touch = { pointerType: "touch" };
    fireEvent.pointerDown(bar, touch);
    fireEvent.pointerLeave(bar, touch);
    fireEvent.click(bar);
    expect(c.querySelector(".lb-tip")).toHaveTextContent("1 h · 30 pages");
    fireEvent.pointerDown(screen.getByRole("heading", { level: 1 }), touch);
    expect(c.querySelector(".lb-tip")).toBeNull();
  });

  it("goes through the days with the arrow keys", async () => {
    show(stats);
    const c = await card();
    const user = userEvent.setup();
    const days = within(c).getByRole("group", { name: /days of this read/ });
    days.focus();
    await user.keyboard("{ArrowRight}{ArrowRight}");
    expect(c.querySelector(".lb-tip")).toHaveTextContent("2 h 05");
    await user.keyboard("{End}{ArrowRight}");
    expect(c.querySelector(".lb-tip")).toHaveTextContent("1 min");
    await user.keyboard("{Escape}");
    expect(c.querySelector(".lb-tip")).toBeNull();
  });

  it("shows the highlights one at a time in the card, and no second list", async () => {
    show(stats, [quote(1, { text: ". Tomorrow", note: "Mine", chapterTitle: "12 A LANTERN ON THE QUAY" }), quote(2)]);
    const c = await card();
    const shown = () => c.querySelector("figure.on")!.textContent;
    expect(shown()).toBe(`TomorrowMineA Lantern on the Quay · ${week(2)} 2 Jun`);
    await userEvent.click(within(c).getByRole("button", { name: "Highlight 2 of 2" }));
    expect(shown()).toContain("Quote 2");
    expect(document.querySelector(".bp-qs")).toBeNull();
  });

  it("keeps the list below for a book with more highlights than the card holds", async () => {
    show(stats, Array.from({ length: CARD_QUOTES + 1 }, (_, i) => quote(i + 1)));
    const c = await card();
    expect(within(c).getAllByRole("button")).toHaveLength(CARD_QUOTES);
    expect(document.querySelector(".bp-qs")).not.toBeNull();
  });

  it("shows only the highlights of a book without logged days", async () => {
    show({ ...stats, lookBack: undefined }, [quote(1)]);
    const c = await card();
    expect(c).toHaveTextContent("Quote 1");
    expect(c.querySelector(".lb-figs, .lb-days")).toBeNull();
  });

  it("compares the speed with the usual one", async () => {
    const speed = { pagesPer: "hour" as const, speed: 48.4, usual: 43.2, percent: 12 };
    const last = async (v: Partial<typeof speed> | { pagesPer: "day" }) => {
      const { unmount } = show({ ...stats, lookBack: { ...back, speed: { ...speed, ...v } } });
      const text = figures(await card()).at(-1);
      unmount();
      return text;
    };
    expect(await last({})).toBe("Speed|12%faster|48 pages/h, usually 43");
    expect(await last({ percent: -20 })).toContain("20%slower");
    expect(await last({ percent: 6 })).toContain("6%faster");
    expect(await last({ percent: -5 })).toContain("As usual");
    expect(await last({ pagesPer: "day" })).toContain("48 pages a day, usually 43");
  });

  it("speaks of pages where the times are not known", async () => {
    show({ ...stats, minutesSpent: undefined, lookBack: { ...back, timed: false, fastestDay: undefined, pagesPerHour: undefined, longestRun: undefined } });
    const c = await card();
    expect(figures(c)).toEqual([`Longest day|60pages|${week(2)} 2 Jun`, "Read on|3days|of 4 days"]);
    await userEvent.hover(c.querySelectorAll(".lb-bars i")[1]);
    expect(c.querySelector(".lb-tip span")).toHaveTextContent(/^60 pages$/);
  });

  it("is not there without days and highlights, nor for a book being read", async () => {
    const { unmount } = show({ ...stats, lookBack: undefined });
    await screen.findByText("Start to finish");
    expect(screen.queryByText("Looking back")).toBeNull();
    unmount();
    show(stats, [quote(1)], "reading");
    await screen.findByText("Quote 1");
    expect(screen.queryByText("Looking back")).toBeNull();
    expect(document.querySelector(".bp-qs")).not.toBeNull();
  });
});

describe("the bars", () => {
  it("become weeks for a very long read, with nothing lost", () => {
    const from = "2026-01-05";
    const day = (n: number) => new Date(Date.parse(`${from}T00:00:00Z`) + n * 86_400_000).toISOString().slice(0, 10);
    const lb = { ...back, days: [0, 6, 7, WEEKS_FROM - 1].map((n) => ({ day: day(n), pages: 10, minutes: 20 })), longestDay: { day: day(7), pages: 10, minutes: 20 } };
    expect(barsOf(lb, from, day(WEEKS_FROM - 2))).toHaveLength(WEEKS_FROM - 1);
    const bars = barsOf(lb, from, day(WEEKS_FROM - 1));
    expect(bars).toHaveLength(14);
    expect(bars[0]).toMatchObject({ from, to: day(6), pages: 20, minutes: 40, height: 100, longest: false });
    expect(bars[1]).toMatchObject({ minutes: 20, height: 50, longest: true });
    expect(bars[13]).toMatchObject({ from: day(91), to: day(92), minutes: 20 });
  });

  it("tidy a chapter's name only when it is all capitals", () => {
    expect(["38 HARBOUR’S EDGE", "Chapter Five", "7 of Nine", "1984", "THE END"].map(chapterName)).toEqual(["Harbour’s Edge", "Chapter Five", "7 of Nine", "1984", "The End"]);
  });
});
