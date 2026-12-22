// The width of "Open book" under the author on a phone (owner, 2026-12-22): flush
// with the author line; an author too short for the button hands over to the title.
import { expect, it } from "vitest";
import { OPEN_MIN, openWidth } from "./OpenBook";

it("follows the author line, however long the title is", () => {
  expect(openWidth(164, 190)).toBe(164);
  expect(openWidth(198, 60)).toBe(198);
  expect(openWidth(OPEN_MIN, 190)).toBe(OPEN_MIN);
});

it("follows the title when the author is narrower than the smallest button", () => {
  expect(openWidth(OPEN_MIN - 1, 176)).toBe(176);
  expect(openWidth(84, 141)).toBe(141);
});

it("keeps the smallest size when author and title are both short", () => {
  expect(openWidth(84, 60)).toBe(OPEN_MIN);
});
