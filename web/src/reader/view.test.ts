import { describe, expect, it } from "vitest";
import { currentEntry, type ReaderBook } from "./view";

const entry = (title: string, file: string | null, id: string | null = null) => ({ title, depth: 0, file, id });
const book = {
  chapters: ["cover", "one", "two"].map((file) => ({ file })),
  contents: [entry("Part", null), entry("One", "one"), entry("Two", "two"), entry("Two, a", "two", "a"), entry("Two, b", "two", "b")],
} as unknown as ReaderBook;
const anchors: Record<string, number> = { a: 3, b: 5 };
const at = (file: string, page: number) => currentEntry(book, file, page, (id) => anchors[id] ?? null);

describe("the contents entry of a page", () => {
  it("is none before the first one, or for a file the book does not have", () => {
    expect(at("cover", 1)).toBe(-1);
    expect(at("elsewhere", 1)).toBe(-1);
  });

  it("is the last one that starts on the page or before, also within one file", () => {
    expect(at("one", 9)).toBe(1);
    expect(at("two", 1)).toBe(2);
    expect(at("two", 2)).toBe(2);
    expect(at("two", 3)).toBe(3);
    expect(at("two", 5)).toBe(4);
  });
});
