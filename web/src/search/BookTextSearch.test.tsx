// The book page's search inside the book: a passage opens the reader there.
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { BookTextSearchResult } from "../api/search";
import { json, serve, type Req } from "../test/http";
import { renderAt } from "../test/render";
import { BookTextSearch } from "./BookTextSearch";

describe("search on the book page", () => {
  it("makes each passage a link to the reader at that hit, in a window of its own", async () => {
    serve({
      "GET /api/books/7/text-search": (r: Req) =>
        json({
          query: r.query.get("q")!, indexed: true, matches: 2,
          items: [
            { page: 1, chapter: "Harbour", file: "OEBPS/one.xhtml", match: 2, parts: [{ text: "grey sea", hit: true }] },
            { page: 2, parts: [{ text: "no place", hit: true }] },
          ],
        } satisfies BookTextSearchResult),
    });
    renderAt(<BookTextSearch bookId={7} />, { url: "/books/7?find=grey%20sea" });
    const link = (await screen.findByText("grey sea")).closest("a")!;
    expect(link).toHaveAttribute("href", "/read/7?q=grey+sea&file=OEBPS%2Fone.xhtml&match=2");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveTextContent("Harbourgrey sea");
    expect(screen.getByText("no place").closest("a")).toBeNull();
  });
});
