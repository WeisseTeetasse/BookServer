// What the UI calls the reading statuses: one set of words everywhere; a read book is "Read" (owner, 2026-12-17).
import { describe, expect, it } from "vitest";
import { STATUS_LABEL } from "./status";
import { describeFilter } from "./shelves";
import { STATUS, statusLabel } from "../library/parts";

describe("reading status labels", () => {
  it("names the four statuses, a read book is Read", () => {
    expect(STATUS_LABEL).toEqual({ want: "Want to read", reading: "Reading", read: "Read", dnf: "DNF" });
  });

  it("the library's status list and filters use the same words, in the order want, reading, read, dnf", () => {
    expect(STATUS.map((s) => [s.key, s.label])).toEqual([
      ["want", "Want to read"],
      ["reading", "Reading"],
      ["read", "Read"],
      ["dnf", "DNF"],
    ]);
    expect(statusLabel("read")).toBe("Read");
  });

  it("a smart shelf's rule says Read", () => {
    expect(describeFilter({ status: "read" })).toBe("Read");
  });

  it("no status is called Finished anywhere", () => {
    expect(Object.values(STATUS_LABEL)).not.toContain("Finished");
  });
});
