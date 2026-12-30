import { describe, expect, it } from "vitest";
import { addDays, addMonths, count, daysBetween, hours, minutes, title, weekday, word } from "./format";

describe("days and months as text", () => {
  it("counts through month ends, leap days and the clock changes", () => {
    expect(addDays("2024-02-28", 1)).toBe("2024-02-29");
    expect(addDays("2026-03-28", 2)).toBe("2026-03-30");
    expect(addDays("2026-01-01", -1)).toBe("2025-12-31");
    expect(daysBetween("2026-10-24", "2026-10-26")).toBe(2);
    expect(addMonths("2026-01", -1)).toBe("2025-12");
    expect(addMonths("2025-12", 1)).toBe("2026-01");
  });

  it("starts the week on Monday", () => {
    expect(weekday("2026-05-17")).toBe(6);
    expect(weekday("2026-05-18")).toBe(0);
  });
});

describe("words", () => {
  it("writes amounts", () => {
    expect([minutes(59), minutes(60), minutes(174)]).toEqual(["59 min", "1 h", "2 h 54 min"]);
    expect([hours(59), hours(1833), hours(90_000)]).toEqual(["59 min", "31 h", "1,500 h"]);
    expect([count(1, "book"), count(0, "book"), count(1336, "page")]).toEqual(["1 book", "0 books", "1,336 pages"]);
    expect([word(0), word(3), word(12)]).toEqual(["No", "Three", "12"]);
  });

  it.each([
    ["Quiet Harbour: A Novel", "Quiet Harbour"],
    ["Quiet Harbour Book Two of The Coast War", "Quiet Harbour"],
    ["Quiet Harbour, Book 3 of the Coast", "Quiet Harbour"],
    ["The Book of Harbours", "The Book of Harbours"],
    [": odd", ": odd"],
  ])("shortens the title %s", (long, want) => expect(title(long)).toBe(want));
});
