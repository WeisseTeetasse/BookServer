// The Stats pages: the figures come from the server and are only put into
// words here; the period lives in the address.
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import type { StatsBook, StatsBooks, StatsGoal, StatsHabits, StatsMonth, StatsTaste, StatsYear, StatsYears } from "../api/stats";
import { apiError, json, sent, serve, write, writes } from "../test/http";
import { renderAt } from "../test/render";
import { BooksPage } from "./BooksPage";
import { addDays } from "./format";
import { GoalPage, headline } from "./GoalPage";
import { HabitsPage, partOfDay } from "./HabitsPage";
import { MonthPage } from "./MonthPage";
import { DayBars, pagesOf } from "./parts";
import { RecapPage, tell } from "./RecapPage";
import { TastePage } from "./TastePage";
import { YearPage } from "./YearPage";

const harbour: StatsBook = { key: "7", bookId: 7, title: "Quiet Harbour: A Novel", authors: ["Ada Example"], pages: 400, rating: 4.5, startedAt: "2026-05-02", finishedAt: "2026-05-05", days: 4, listened: false };
const tide: StatsBook = { key: "hc9", hardcoverBookId: 9, title: "High Tide", authors: ["Ben Example"], pages: 300, startedAt: "2026-05-05", finishedAt: "2026-05-05", days: 1, listened: true, listenedBy: "guess" };
const books = [harbour, tide];

const sum = { pages: 0, estimatedPages: 0, minutes: 0, readingDays: 0, books: 0, listened: 0 };
const dayList = (from: string, n: number) => Array.from({ length: n }, (_, i) => ({ day: addDays(from, i), pages: 0, estimatedPages: 0, minutes: 0 }));
const monthsOf = (year: number) => Array.from({ length: 12 }, (_, i) => `${year}-${String(i + 1).padStart(2, "0")}`);

function may(p: Partial<StatsMonth> = {}): StatsMonth {
  const days = dayList("2026-05-01", 31).map((d) => ({ ...d, books: [] as StatsMonth["days"][0]["books"] }));
  days[1] = { ...days[1], pages: 60, minutes: 45, books: [{ key: "7", pages: 60, minutes: 45, started: true, finished: false }] };
  days[4] = { ...days[4], pages: 90, minutes: 70, books: [{ key: "7", pages: 90, minutes: 70, started: false, finished: true }, { key: "hc9", pages: 0, minutes: 0, started: true, finished: true }] };
  return {
    month: "2026-05", today: "2026-06-10", first: "2026-04", last: "2026-06",
    months: monthsOf(2026).map((month, i) => ({ month, books: i === 4 ? 2 : 0 })),
    days, finished: ["7", "hc9"], sum: { ...sum, pages: 150, minutes: 115, readingDays: 2, books: 2, listened: 1 }, daysSoFar: 31,
    bestDay: { day: "2026-05-05", pages: 90, estimatedPages: 0, minutes: 70 }, ratingAverage: 4.5, bookOfMonth: "7",
    before: { ...sum, pages: 100, books: 3 }, goal: { goal: 40, books: 18 }, books, ...p,
  };
}

const at = (ui: ReactElement, url: string) => ({ user: userEvent.setup(), ...renderAt(ui, { url }) });

describe("month", () => {
  it("shows a calendar of covers and the best day at the side", async () => {
    serve({ "GET /api/stats/month": may() });
    const { user } = at(<MonthPage />, "/stats?month=2026-05");
    expect(await screen.findByRole("heading", { level: 1, name: /^May\s*2026$/ })).toBeInTheDocument();
    expect(sent("GET", "/api/stats/month")[0].query.get("month")).toBe("2026-05");
    expect(screen.getByRole("heading", { name: "Tuesday, 5 May" })).toBeInTheDocument();
    expect(screen.getByText("2 of 31")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "5 May: 90 pages, Quiet Harbour: A Novel, High Tide" })).toHaveAttribute("aria-pressed", "true");
    await user.click(screen.getByRole("button", { name: /^2 May: 60 pages/ }));
    expect(screen.getByRole("heading", { name: "Saturday, 2 May" })).toBeInTheDocument();
    expect(screen.getByText("45 min, started")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "3 May: 0 pages" }));
    expect(screen.getByText("Nothing read.")).toBeInTheDocument();
  });

  it("goes to the months there are, no further", async () => {
    serve({ "GET /api/stats/month": may() });
    at(<MonthPage />, "/stats?month=2026-05");
    expect(await screen.findByRole("link", { name: "Month before" })).toHaveAttribute("href", "/stats?month=2026-04");
    const months = screen.getByRole("navigation", { name: "Months of 2026" });
    expect(within(months).getByRole("link", { name: /Jun/ })).toHaveAttribute("href", "/stats?month=2026-06");
    expect(within(months).queryByRole("link", { name: /Jul/ })).toBeNull();
    // The other pages open on the same period.
    const tabs = screen.getByRole("navigation", { name: "Stats pages" });
    expect(within(tabs).getByRole("link", { name: "Recap" })).toHaveAttribute("href", "/stats/recap?month=2026-05");
    expect(within(tabs).getByRole("link", { name: "Habits" })).toHaveAttribute("href", "/stats/habits?year=2026");
  });

  it("leaves days to come empty and has no arrow past today's month", async () => {
    serve({ "GET /api/stats/month": may({ today: "2026-05-05", last: "2026-05", first: "2026-05" }) });
    at(<MonthPage />, "/stats");
    expect(await screen.findByRole("button", { name: /^5 May/ })).toBeInTheDocument();
    expect(sent("GET", "/api/stats/month")[0].query.has("month")).toBe(false);
    expect(screen.queryByRole("button", { name: /^6 May/ })).toBeNull();
    expect(screen.queryByRole("link", { name: /Month (before|after)/ })).toBeNull();
  });

  it("corrects a guessed audiobook, by its Hardcover id when it is not in the library", async () => {
    let now = may();
    serve({
      "GET /api/stats/month": () => json(now),
      "PUT /api/stats/listened": () => {
        now = may({ books: [harbour, { ...tide, listened: false, listenedBy: "owner" }] });
        return new Response(null, { status: 204 });
      },
    });
    const { user } = at(<MonthPage />, "/stats?month=2026-05");
    expect(await screen.findByText("5 May · listened")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Listened to High Tide" }));
    expect(await screen.findByText("5 May · 300 pages")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Listened to High Tide" })).toHaveAttribute("aria-pressed", "false");
    expect(writes()).toEqual([write("PUT", "/api/stats/listened", { hardcoverBookId: 9, listened: false })]);
  });

  it("says so where the pages are only estimated", async () => {
    serve({ "GET /api/stats/month": may({ sum: { ...sum, estimatedPages: 1824, books: 4 }, bestDay: undefined }) });
    at(<MonthPage />, "/stats?month=2026-05");
    expect(await screen.findByText("~1,824")).toBeInTheDocument();
    expect(screen.getByText(/pages are estimated from start and finish dates/)).toBeInTheDocument();
    expect(screen.queryByText("days with reading")).toBeNull();
  });

  it("ignores a month that is none", async () => {
    serve({ "GET /api/stats/month": may() });
    at(<MonthPage />, "/stats?month=2026-13");
    await screen.findByRole("heading", { level: 1, name: /May/ });
    expect(sent("GET", "/api/stats/month")[0].query.has("month")).toBe(false);
  });

  it("says when the stats cannot be loaded, and tries again", async () => {
    let up = false;
    serve({ "GET /api/stats/month": () => (up ? json(may()) : apiError(500, "disk full")) });
    const { user } = at(<MonthPage />, "/stats");
    const again = await screen.findByRole("button", { name: /try again/i });
    expect(screen.getByRole("navigation", { name: "Stats pages" })).toBeInTheDocument(); // the other pages stay in reach
    up = true;
    await user.click(again);
    expect(await screen.findByRole("heading", { name: "2 books finished" })).toBeInTheDocument();
  });
});

describe("recap", () => {
  it("tells the month in sentences", () => {
    expect(tell(may())).toBe(
      "That is 50 more than in April, and you finished 2 books, one fewer than in April. One of them you listened to. " +
        "Your biggest day was Tuesday the 5th with 90 pages, when you finished Quiet Harbour and High Tide and started High Tide.",
    );
    expect(tell(may({ today: "2026-05-20", before: { ...sum, pages: 150, books: 2 } }))).toContain("That is as many as in April so far, and you finished 2 books, as many as in April.");
    expect(tell(may({ before: undefined, sum: { ...sum, books: 1, listened: 1 }, bestDay: undefined }))).toBe("You finished 1 book. You listened to all of them.");
    expect(tell(may({ sum, bestDay: undefined }))).toBe("");
  });

  it("shows the book of the month and the others", async () => {
    serve({ "GET /api/stats/month": may() });
    at(<RecapPage />, "/stats/recap?month=2026-05");
    expect(await screen.findByRole("heading", { name: "You read 150 pages in May." })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Quiet Harbour" })).toHaveAttribute("href", "/books/7");
    expect(screen.getByText("400 pages in 4 days")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "High Tide" })).toBeInTheDocument(); // not in the library: no link
    expect(screen.getByText("18 of 40")).toBeInTheDocument();
  });

  it("has nothing to tell about an empty month", async () => {
    serve({ "GET /api/stats/month": may({ sum, finished: [], books: [], bookOfMonth: undefined, bestDay: undefined, days: may().days.map((d) => ({ ...d, books: [] })) }) });
    at(<RecapPage />, "/stats/recap?month=2026-05");
    expect(await screen.findByText("No reading was logged and no book was finished.")).toBeInTheDocument();
  });
});

const year = (p: Partial<StatsYear> = {}): StatsYear => ({
  year: 2026, today: "2026-06-10", years: [2026, 2025, 2024, 2023, 2022], loggedSince: "2026-03-24", sum: { ...sum, pages: 150, books: 2, listened: 1 },
  months: monthsOf(2026).map((month, i) => ({ ...sum, month, ...(i === 4 ? { pages: 150, books: 2 } : {}) })),
  days: dayList("2026-01-01", 365), finished: ["7", "hc9"], books, ...p,
});

describe("year", () => {
  it("opens on this month and shows another one on a click", async () => {
    serve({ "GET /api/stats/year": year() });
    const { user } = at(<YearPage />, "/stats/year");
    expect(await screen.findByRole("heading", { level: 1, name: /^2026\s*2 books, 1 listened$/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "June, 0 books" })).toHaveAttribute("aria-pressed", "true");
    await user.click(screen.getByRole("button", { name: "May, 2 books" }));
    expect(screen.getByRole("link", { name: "May" })).toHaveAttribute("href", "/stats?month=2026-05");
    // Both books of the 5th stand on its bar, and on the hills.
    expect(screen.getAllByTitle(/^High Tide/)).toHaveLength(2);
    expect(screen.getAllByTitle(/^Quiet Harbour/)).toHaveLength(2);
  });

  it.each([[20, 10], [10, 20]])("tells %i logged and %i estimated pages apart", async (pages, estimatedPages) => {
    const y = year();
    serve({ "GET /api/stats/year": year({ months: y.months.map((m) => (m.month === "2026-06" ? { ...m, pages, estimatedPages } : m)) }) });
    at(<YearPage />, "/stats/year");
    const panel = (await screen.findByRole("link", { name: "June" })).closest("section")!;
    expect(panel).toHaveTextContent(`${pages} pages read`);
    expect(panel).toHaveTextContent(`about ${estimatedPages} more estimated`);
  });

  it("offers the latest years as buttons and the earlier ones in a list", async () => {
    serve({ "GET /api/stats/year": year() });
    const { user, router } = at(<YearPage />, "/stats/year");
    const years = await screen.findByRole("group", { name: "Year" });
    expect(within(years).getAllByRole("link").map((a) => a.textContent)).toEqual(["2026", "2025", "2024", "All years"]);
    await user.selectOptions(within(years).getByRole("combobox", { name: "Earlier years" }), "2022");
    await waitFor(() => expect(router.state.location.search).toBe("?year=2022"));
    await waitFor(() => expect(sent("GET", "/api/stats/year").at(-1)!.query.get("year")).toBe("2022"));
  });

  it("shows all years as towers", async () => {
    const all: StatsYears = {
      books, pages: 400, undated: 3, scopes: [2026, 2025],
      years: [
        { year: 2025, finished: [], pages: 0, listened: 0 },
        { year: 2026, finished: ["7", "hc9"], pages: 400, listened: 1, ratingAverage: 4.5, longest: "7", topAuthor: { name: "Ada Example", pages: 400, finished: ["7", "hc9"] } },
      ],
    };
    serve({ "GET /api/stats/years": all });
    const { user } = at(<YearPage />, "/stats/year?year=0");
    expect(await screen.findByRole("button", { name: "2026, 2 books" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("2 books, 1 listened, 4.5 stars on average")).toBeInTheDocument();
    expect(screen.getByText("Quiet Harbour, 400 pages")).toBeInTheDocument();
    expect(screen.getByText("3 more read books without a finish date.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "2025, 0 books" }));
    expect(screen.getByText("0 books")).toBeInTheDocument();
  });
});

describe("habits", () => {
  const habits = (p: Partial<StatsHabits> = {}): StatsHabits => ({
    year: 2026, today: "2026-06-10", years: [2026], weekdays: [52, 51, 47, 37, 28, 66, 82], minutesSince: "2026-03-24", loggedSince: "2026-03-24",
    currentStreak: 12, longestStreak: 40, readingDays: 60, days: dayList("2026-01-01", 161), byYear: [], pagesPerHour: 44, speeds: [{ key: "7", pagesPerHour: 44 }], books: [harbour], ...p,
  });
  const sittings = { from: "2026-04-16", to: "2026-06-01", count: 3, hours: Array.from({ length: 24 }, (_, h) => (h === 21 ? 120 : 0)), bestFrom: 21, bestShare: 0.5, longestMinutes: 86, longestDay: "2026-05-02" };

  it("names the time of day", () => {
    expect([1, 4, 6, 9, 12, 15, 18, 21, 23].map(partOfDay)).toEqual(["night", "early morning", "early morning", "morning", "midday", "afternoon", "evening", "late evening", "night"]);
  });

  it("puts the figures into words", async () => {
    serve({ "GET /api/stats/habits": habits({ sittings }) });
    at(<HabitsPage />, "/stats/habits");
    expect(await screen.findByRole("heading", { name: "You are a late evening reader" })).toBeInTheDocument();
    expect(screen.getByText(/^50% of your 2 h of reading fall between 21:00 and midnight/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Sunday is your best day" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "12 days in a row" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "44 pages an hour" })).toBeInTheDocument();
  });

  it("says that the times of day fill in by themselves", async () => {
    serve({ "GET /api/stats/habits": habits() });
    at(<HabitsPage />, "/stats/habits");
    expect(await screen.findByText(/^This fills in by itself as you read/)).toBeInTheDocument();
  });

  it("speaks of a past year as past", async () => {
    serve({ "GET /api/stats/habits": habits({ year: 2025, today: "2026-06-10" }) });
    at(<HabitsPage />, "/stats/habits?year=2025");
    expect(await screen.findByText("No times of day are known for this year.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "At most 40 days in a row" })).toBeInTheDocument();
  });
});

describe("books", () => {
  const figures = (p: Partial<StatsBooks> = {}): StatsBooks => ({
    year: 2026, years: [2026], finished: ["7", "hc9"], noDates: 1, averageDays: 2.5, medianDays: 1,
    records: [{ kind: "longest", key: "7", value: 400 }, { kind: "fastest", key: "7", value: 100 }, { kind: "bestRated", key: "7", value: 4.5 }], byYear: [{ year: 2026, books: 2, averageDays: 2.5 }], books, ...p,
  });

  it("shows how long books take and the records", async () => {
    serve({ "GET /api/stats/books": figures() });
    at(<BooksPage />, "/stats/books");
    expect(await screen.findByRole("heading", { name: "A book takes you 3 days" })).toBeInTheDocument();
    expect(screen.getByText(/Half of these 2 books took 1 day or less\. 1 more book finished without a start date\./)).toBeInTheDocument();
    expect(screen.getByText("100 pages a day")).toBeInTheDocument();
    expect(screen.getByText("4.5 stars")).toBeInTheDocument();
  });

  it("says when there are none", async () => {
    serve({ "GET /api/stats/books": figures({ finished: [], records: [], byYear: [], books: [], noDates: 0 }) });
    at(<BooksPage />, "/stats/books");
    expect(await screen.findByText("No book in 2026 has both a start and a finish date.")).toBeInTheDocument();
    expect(screen.getByText("No books finished in 2026.")).toBeInTheDocument();
  });
});

describe("taste", () => {
  const taste = (p: Partial<StatsTaste> = {}): StatsTaste => ({
    year: 2026, years: [2026], rated: ["7"], ratingAverage: 4.5, withGenres: 2, genres: [{ name: "Fantasy", books: 2, share: 1, shareAll: 0.8 }, { name: "War", books: 1, share: 0.5, shareAll: 0.2 }],
    moods: [{ name: "Dark", books: 2 }], authors: [{ name: "Ada Example", pages: 400, finished: ["7"] }], highlighted: [{ key: "7", count: 3 }], books, ...p,
  });

  it("shows ratings, genres, authors and highlights", async () => {
    serve({ "GET /api/stats/taste": taste() });
    at(<TastePage />, "/stats/taste");
    expect(await screen.findByRole("heading", { name: "You gave 4.5 stars on average" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Mostly fantasy and war" })).toBeInTheDocument();
    expect(screen.getByText("1 book, 400 pages read")).toBeInTheDocument();
  });

  it("copes with a year without any of it", async () => {
    serve({ "GET /api/stats/taste": taste({ rated: [], ratingAverage: undefined, withGenres: 0, genres: [], moods: [], authors: [], highlighted: [], books: [] }) });
    at(<TastePage />, "/stats/taste");
    expect(await screen.findByText("No rated books in 2026.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Genres" })).toBeInTheDocument();
  });
});

describe("goal", () => {
  const goal = (p: Partial<StatsGoal> = {}): StatsGoal => ({
    year: 2026, today: "2026-12-30", goal: 3, finished: ["7", "hc9"], expected: 2.9, ahead: -0.9, daysLeft: 1, forecast: 3, minutesPerDay: 73,
    next: { key: "8", minutesLeft: 73, pagesLeft: 48 }, goals: [{ year: 2026, goal: 3, books: 2 }], books: [...books, { ...harbour, key: "8", bookId: 8, title: "Far Shore", finishedAt: undefined }], ...p,
  });

  it("puts the goal into a headline", () => {
    expect(headline(goal())).toBe("One book to go");
    expect(headline(goal({ goal: 2 }))).toBe("Goal reached");
    expect(headline(goal({ goal: 1 }))).toBe("Goal passed by one");
    expect(headline(goal({ year: 2025, goal: 4 }))).toBe("Two books short");
    expect(headline(goal({ goal: undefined }))).toBe("Two books finished");
  });

  it("says what is left and which book gets there", async () => {
    serve({ "GET /api/stats/goal": goal() });
    at(<GoalPage />, "/stats/goal");
    expect(await screen.findByText("Finish Far Shore and you reach 3")).toBeInTheDocument();
    expect(screen.getByText("An even pace would be 2.9 today, so you are less than one book behind with 1 day left.")).toBeInTheDocument();
    expect(screen.getByText(/About 1 h 13 min left, 48 pages\. Your average over the last 30 days is 73 minutes a day\./)).toBeInTheDocument();
  });

  it("does without a goal, and has no \"all years\"", async () => {
    serve({ "GET /api/stats/goal": goal({ goal: undefined, goals: [], next: undefined, forecast: 2 }) });
    at(<GoalPage />, "/stats/goal?year=0");
    expect(await screen.findByText("About 2 books at this rate")).toBeInTheDocument();
    expect(screen.getByText(/There is no goal for a number of books this year/)).toBeInTheDocument();
    expect(sent("GET", "/api/stats/goal")[0].query.has("year")).toBe(false);
    expect(screen.queryByRole("link", { name: "All years" })).toBeNull();
  });
});

describe("logged and estimated pages", () => {
  it("are never told as one exact number", () => {
    expect(pagesOf({ pages: 20, estimatedPages: 10 })).toBe("20 pages, plus about 10 estimated");
    expect(pagesOf({ pages: 10, estimatedPages: 20 })).toBe("10 pages, plus about 20 estimated");
    expect(pagesOf({ pages: 10, estimatedPages: 10 })).toBe("10 pages, plus about 10 estimated");
    expect(pagesOf({ pages: 1, estimatedPages: 0 })).toBe("1 page");
    expect(pagesOf({ pages: 0, estimatedPages: 1200 })).toBe("about 1,200 pages");
  });

  it("share a day's bar, the estimate pale on top", () => {
    const { container } = render(<DayBars days={[{ day: "2026-05-01", pages: 20, estimatedPages: 10 }, { day: "2026-05-02", pages: 0, estimatedPages: 15 }, { day: "2026-05-03", pages: 0, estimatedPages: 0 }]} />);
    const bars = [...container.querySelectorAll(".sx-days > div")].map((d) => [...d.querySelectorAll("i")].map((i) => i.className.trim()));
    expect(bars).toEqual([["est top", "on under"], ["est"], [""]]);
    expect(screen.getByTitle("1: 20 pages, plus about 10 estimated")).toBeInTheDocument();
  });
});

describe("charts of many covers", () => {
  it("take the small picture; the detail beside them the usual one", async () => {
    const own = { ...harbour, coverUrl: "/api/books/7/cover?v=3" };
    const away = { ...tide, coverUrl: "https://covers.example/9.jpg" };
    const year = { year: 2026, pages: 700, estimatedPages: 0, finished: ["7", "hc9"], listened: 1 };
    serve({ "GET /api/stats/years": { years: [year], scopes: [2026], pages: 700, undated: 0, books: [own, away] } });
    const { container } = at(<YearPage />, "/stats/year?year=0");
    await screen.findByRole("button", { name: "2026, 2 books" });
    const pictures = (where: string) => [...container.querySelectorAll(`${where} img`)].map((i) => i.getAttribute("src"));
    // Hardcover's pictures have one size only.
    expect(pictures(".sx-towers")).toEqual(["/api/books/7/cover?v=3&size=small", "https://covers.example/9.jpg"]);
    expect(pictures(".sx-stacks")).toEqual(["/api/books/7/cover?v=3", "https://covers.example/9.jpg"]);
  });
});
