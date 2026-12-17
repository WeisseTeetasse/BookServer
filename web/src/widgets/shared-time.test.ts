// Widget dates: calendar days in the reader's zone (Europe/Vienna) for "today" / "yesterday" / "n days ago", reading time, short days.
import { afterEach, describe, expect, it, vi } from "vitest";
import { daysAgo, duration, shortDay } from "./shared-time";

function at(iso: string) {
  vi.useFakeTimers();
  vi.setSystemTime(new Date(iso));
}
afterEach(() => vi.useRealTimers());

describe("daysAgo", () => {
  it("is empty without a date", () => {
    expect(daysAgo(undefined)).toBe("");
    expect(daysAgo(null)).toBe("");
    expect(daysAgo("")).toBe("");
  });

  it("counts calendar days in Vienna, not 24-hour spans or UTC days", () => {
    at("2026-12-17T07:00:00Z"); // 08:00 in Vienna
    expect(daysAgo("2026-12-16T23:30:00Z")).toBe("today"); // 00:30 on the 17th in Vienna
    expect(daysAgo("2026-12-16T22:30:00Z")).toBe("yesterday"); // 23:30 on the 16th
    at("2026-12-16T23:30:00Z"); // 00:30 on the 17th in Vienna (still the 16th in UTC)
    expect(daysAgo("2026-12-16T21:00:00Z")).toBe("yesterday"); // 22:00 on the 16th, only 2.5 h earlier
  });

  it("reads today for later the same day or a time in the future", () => {
    at("2026-12-17T09:00:00Z");
    expect(daysAgo("2026-12-17T20:00:00Z")).toBe("today");
    expect(daysAgo("2026-12-20T10:00:00Z")).toBe("today");
  });

  it("counts days, then weeks", () => {
    at("2026-12-17T11:00:00Z");
    expect(daysAgo("2026-12-14T11:00:00Z")).toBe("3 days ago");
    expect(daysAgo("2026-12-04T11:00:00Z")).toBe("13 days ago");
    expect(daysAgo("2026-12-03T11:00:00Z")).toBe("2 weeks ago");
    expect(daysAgo("2026-10-19T11:00:00Z")).toBe("8 weeks ago"); // 59 days
  });

  it("counts a day across the change from summer time as one day", () => {
    // Clocks went back on 25 Oct 2026 in Vienna; that day had 25 hours.
    at("2026-10-27T11:00:00Z");
    expect(daysAgo("2026-10-24T10:00:00Z")).toBe("3 days ago");
    at("2026-10-26T06:00:00Z");
    expect(daysAgo("2026-10-25T05:00:00Z")).toBe("yesterday");
  });

  it("shows the date from 60 days on, with the year only when it is another year", () => {
    at("2026-12-17T11:00:00Z");
    expect(daysAgo("2026-09-01T11:00:00Z")).toBe("Sep 1");
    expect(daysAgo("2025-09-01T11:00:00Z")).toBe("Sep 1, 2025");
  });
});

describe("duration (reading time)", () => {
  it.each([
    [0, "0 min"],
    [45, "45 min"],
    [59, "59 min"],
    [60, "1 h"],
    [120, "2 h"],
    [200, "3 h 20 min"],
  ])("%i minutes read %s", (m, want) => {
    expect(duration(m)).toBe(want);
  });
});

describe("shortDay", () => {
  it("shows the calendar day of a YYYY-MM-DD date, whatever the zone", () => {
    expect(shortDay("2026-12-12")).toBe("Dec 12");
    expect(shortDay("2026-01-01")).toBe("Jan 1");
    expect(shortDay("2026-12-31", true)).toBe("Dec 31, 2026");
  });
});
