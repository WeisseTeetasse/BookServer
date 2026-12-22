import { describe, expect, it } from "vitest";
import { passageHref, passageOf } from "./passage";

const snippet = { page: 2, parts: [{ text: "x" }] };

describe("a passage's address", () => {
  it("names the search, the chapter and the match, and reads back the same", () => {
    const href = passageHref(12, '"grey sea" & more', { ...snippet, file: "OEBPS/Text/a b#1.xhtml", match: 3 })!;
    expect(href.startsWith("/read/12?")).toBe(true);
    const params = new URL(href, "http://x").searchParams;
    expect(passageOf(params)).toEqual({ q: '"grey sea" & more', file: "OEBPS/Text/a b#1.xhtml", match: 3 });
  });

  it("is missing for a passage the reader cannot open", () => {
    expect(passageHref(12, "sea", snippet)).toBeNull();
  });

  it("is not read from an address without a search or a chapter", () => {
    expect(passageOf(new URLSearchParams("file=a.xhtml&match=1"))).toBeNull();
    expect(passageOf(new URLSearchParams("q=sea"))).toBeNull();
    expect(passageOf(new URLSearchParams("q=%20&file=a.xhtml"))).toBeNull();
  });

  it("takes an odd match number for the first", () => {
    for (const match of ["-2", "1.5", "x"]) expect(passageOf(new URLSearchParams({ q: "sea", file: "a", match }))!.match).toBe(0);
    expect(passageOf(new URLSearchParams("q=sea&file=a"))!.match).toBe(0);
  });
});
