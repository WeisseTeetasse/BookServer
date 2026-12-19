// Small API helpers: errors from the server's { error } body, which dropped files count as books, the words for a smart shelf's rule.
import { describe, expect, it } from "vitest";
import { absoluteUrl, unwrap } from "./client";
import { isBookFile } from "./library";
import { describeFilter } from "./shelves";

describe("unwrap", () => {
  const res = (status: number, statusText = "") => new Response(null, { status, statusText });

  it("returns the data of a successful response", () => {
    expect(unwrap({ data: { id: 1 }, response: res(200) })).toEqual({ id: 1 });
  });

  it("throws the server's error message", () => {
    expect(() => unwrap({ error: { error: "shelf not found" }, response: res(404) })).toThrow("shelf not found");
  });

  it("throws the status when the server sent no message or no data", () => {
    expect(() => unwrap({ error: "oops", response: res(502, "Bad Gateway") })).toThrow("502 Bad Gateway");
    expect(() => unwrap({ response: res(204) })).toThrow("204");
  });
});

describe("absoluteUrl", () => {
  it("leaves full URLs alone and keeps server paths on the API's origin (same origin here)", () => {
    expect(absoluteUrl("https://assets.example/cover.jpg")).toBe("https://assets.example/cover.jpg");
    expect(absoluteUrl("/api/books/1/cover")).toBe("/api/books/1/cover");
  });
});

describe("isBookFile", () => {
  it("takes EPUB and KEPUB files by name or type, nothing else", () => {
    expect(isBookFile(new File([], "Dune.epub"))).toBe(true);
    expect(isBookFile(new File([], "DUNE.EPUB"))).toBe(true);
    expect(isBookFile(new File([], "dune.kepub"))).toBe(true);
    expect(isBookFile(new File([], "download", { type: "application/epub+zip" }))).toBe(true);
    expect(isBookFile(new File([], "notes.txt", { type: "text/plain" }))).toBe(false);
    expect(isBookFile(new File([], "cover.jpg", { type: "image/jpeg" }))).toBe(false);
    expect(isBookFile(new File([], "book.epub.zip"))).toBe(false);
  });
});

describe("describeFilter (a smart shelf's rule in words)", () => {
  it("reads like its documented example", () => {
    expect(describeFilter({ status: "read", minRating: 4, addedWithinDays: 30 })).toBe("Read · rated 4+ · added in the last 30 days");
  });

  it("names the author, series and shelf when they are known, and says one otherwise", () => {
    expect(describeFilter({ authorId: 1, seriesId: 2, shelfId: 3 }, { author: "Ada Example", series: "Tides", shelf: "Beach" })).toBe(
      "by Ada Example · in Tides · on Beach",
    );
    expect(describeFilter({ authorId: 1, seriesId: 2, shelfId: 3 })).toBe("one author · one series · on another shelf");
  });

  it("names the Hardcover list", () => {
    expect(describeFilter({ hardcoverListId: 7 }, { list: "Up Next" })).toBe("on Hardcover list Up Next");
    expect(describeFilter({ hardcoverListId: 7 })).toBe("on a Hardcover list");
  });

  it("quotes the search text and writes the language in capitals", () => {
    expect(describeFilter({ q: "sea", language: "de" })).toBe("“sea” · DE");
  });

  it("is 'Every book' for an empty rule and empty without one", () => {
    expect(describeFilter({})).toBe("Every book");
    expect(describeFilter(undefined)).toBe("");
  });
});
