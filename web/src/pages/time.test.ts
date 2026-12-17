// Relative times for jobs and logs ("just now", "5 min ago", "in 3 h", run lengths), checked on a fixed clock in Europe/Vienna.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ago, duration, until } from "./time";

const NOW = new Date("2026-12-17T12:00:00Z"); // 13:00 in Vienna
const before = (s: number) => new Date(NOW.getTime() - s * 1000).toISOString();
const after = (s: number) => new Date(NOW.getTime() + s * 1000).toISOString();

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(NOW);
});
afterEach(() => vi.useRealTimers());

describe("ago", () => {
  it.each([
    [0, "just now"],
    [59, "just now"],
    [5 * 60, "5 min ago"],
    [45 * 60, "45 min ago"],
    [3 * 3600, "3 h ago"],
    [86400, "1 day ago"],
    [2 * 86400, "2 days ago"],
    [6 * 86400, "6 days ago"],
  ])("%i s before now reads %s", (s, want) => {
    expect(ago(before(s))).toBe(want);
  });

  it("reads 'just now' for a time slightly in the future (clock skew)", () => {
    expect(ago(after(30))).toBe("just now");
  });

  it("shows the date (in Vienna) from a week on", () => {
    // 23:30 UTC on 30 Nov is already 1 Dec in Vienna.
    expect(ago("2026-11-30T23:30:00Z")).toBe("12/1/2026");
    expect(ago(before(7 * 86400))).toBe("12/10/2026");
  });
});

describe("until", () => {
  it.each([
    [-10, "soon"],
    [0, "soon"],
    [59, "soon"],
    [12 * 60, "in 12 min"],
    [3 * 3600, "in 3 h"],
  ])("%i s from now reads %s", (s, want) => {
    expect(until(after(s))).toBe(want);
  });

  it("shows date and time (in Vienna) from a day on", () => {
    const s = until("2026-12-19T06:30:00Z");
    expect(s).toContain("12/19/2026");
    expect(s).toContain("7:30"); // 06:30 UTC is 07:30 in Vienna
  });
});

describe("duration (a run's length)", () => {
  it.each([
    ["2026-12-17T10:00:00.000Z", "2026-12-17T10:00:00.400Z", "0.4 s"],
    ["2026-12-17T10:00:00Z", "2026-12-17T10:00:12Z", "12 s"],
    ["2026-12-17T10:00:00Z", "2026-12-17T10:03:05Z", "3 min 5 s"],
  ])("%s to %s is %s", (from, to, want) => {
    expect(duration(from, to)).toBe(want);
  });

  it("is undefined while the run has not started or not finished", () => {
    expect(duration(undefined, "2026-12-17T10:00:00Z")).toBeUndefined();
    expect(duration("2026-12-17T10:00:00Z", undefined)).toBeUndefined();
  });

  // Seconds were rounded after the minutes were taken off, so 1 min 59.6 s read "1 min 60 s".
  it("never shows 60 seconds next to the minutes", () => {
    expect(duration("2026-12-17T10:00:00.000Z", "2026-12-17T10:01:59.600Z")).toBe("2 min 0 s");
  });
});
