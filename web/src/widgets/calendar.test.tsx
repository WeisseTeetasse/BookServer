// Calendar edges in the reader's zone (Europe/Vienna): the widgets show the server's days as they are,
// over both clock changes (29 March and 25 October 2026) and New Year, and "today" starts at local midnight.
import { screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ComponentType } from "react";
import { widgetDefs } from "./registry";
import type { WidgetProps } from "./types";
import { json, serve } from "../test/http";
import { book } from "../test/data";
import { renderAt } from "../test/render";

function show(type: string) {
  const def = widgetDefs[type];
  const C = def.Component as ComponentType<WidgetProps>;
  return renderAt(<C id="w1" opts={{ ...def.defaults }} setOpts={() => {}} size={{ w: 8, h: 4, cols: 12 }} arranging={false} />);
}

function at(iso: string) {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(iso));
}
afterEach(() => vi.useRealTimers());

describe("Reading streak", () => {
  it("has one cell for every day of 53 weeks, each with its own reading", async () => {
    const day = (d: string, pages: number) => ({ day: d, pages, minutes: 0, books: 1 });
    serve({
      "GET /api/home/streak": {
        from: "2026-01-05",
        to: "2027-01-08",
        days: [day("2026-03-28", 1), day("2026-03-29", 2), day("2026-03-30", 3), day("2026-10-25", 4), day("2026-10-26", 5), day("2026-12-31", 6), day("2027-01-01", 7)],
        current: 2,
        longest: 3,
      },
    });
    show("streak");
    await waitFor(() => expect(document.querySelectorAll(".sk-cal .sk-d")).toHaveLength(53 * 7));
    const titles = [...document.querySelectorAll(".sk-cal .sk-d")].map((c) => c.getAttribute("title"));
    // The days counted in UTC, where every one has 24 hours; the two after `to` have no tooltip.
    const want = Array.from({ length: 53 * 7 }, (_, i) => new Date(Date.UTC(2026, 0, 5) + i * 86_400_000)).map((d) =>
      d > new Date("2027-01-08") ? null : d.toLocaleDateString("en-US", { timeZone: "UTC", day: "numeric", month: "short", year: "numeric" }),
    );
    expect(titles.map((t) => t && t.split(":")[0])).toEqual(want);
    expect(titles.filter((t) => t && !t.endsWith("no reading"))).toEqual([
      "Mar 28, 2026: 1 pages",
      "Mar 29, 2026: 2 pages",
      "Mar 30, 2026: 3 pages",
      "Oct 25, 2026: 4 pages",
      "Oct 26, 2026: 5 pages",
      "Dec 31, 2026: 6 pages",
      "Jan 1, 2027: 7 pages",
    ]);
  });
});

describe("Reading goal", () => {
  const goal = (id: number, startDate: string, endDate: string) => ({
    id, metric: "book", goal: 24, progress: 1, startDate, endDate, description: `Goal ${id}`, state: "active", archived: false, expected: 1, ahead: 0, daysLeft: 0,
  });
  const goals = { "GET /api/hardcover/goals": { items: [goal(2026, "2026-01-01", "2026-12-31"), goal(2027, "2027-01-01", "2027-12-31")] } };

  it("keeps the old year's goal up to local midnight", async () => {
    at("2026-12-31T22:30:00Z"); // 23:30 in Vienna
    serve(goals);
    show("goals");
    expect(await screen.findByText("Goal 2026")).toBeInTheDocument();
    expect(screen.getByText(/Ends today/)).toBeInTheDocument();
    expect(screen.queryByText("Goal 2027")).toBeNull();
  });

  it("changes to the new year's goal at local midnight", async () => {
    at("2026-12-31T23:30:00Z"); // 00:30 on 1 January in Vienna, still 2026 in UTC
    serve(goals);
    show("goals");
    expect(await screen.findByText("Goal 2027")).toBeInTheDocument();
    expect(screen.getByText(/364 days left/)).toBeInTheDocument();
    expect(screen.queryByText("Goal 2026")).toBeNull();
  });

  it.each([
    ["2026-03-28T11:00:00Z", "2026-03-30"], // the short day in between
    ["2026-10-24T10:00:00Z", "2026-10-26"], // the long one
  ])("counts two days left from %s to %s", async (now, end) => {
    at(now);
    serve({ "GET /api/hardcover/goals": { items: [goal(1, "2026-01-01", end)] } });
    show("goals");
    expect(await screen.findByText(/2 days left/)).toBeInTheDocument();
  });
});

describe("Year in covers", () => {
  it("asks for the local year and names the local finish day", async () => {
    at("2026-12-31T23:30:00Z"); // 2027 in Vienna
    serve({
      "GET /api/home/finished": (r) =>
        json({ year: Number(r.query.get("year")), items: [{ book: book({ id: 1, title: "Midnight" }), finishedAt: "2026-12-31T23:10:00Z" }] }),
    });
    show("year");
    expect(await screen.findByText("2027 in covers")).toBeInTheDocument();
    expect(await screen.findByTitle("Midnight · read January 1")).toBeInTheDocument();
  });
});
