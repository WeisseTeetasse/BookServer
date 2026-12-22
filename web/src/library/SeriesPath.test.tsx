// The author page: grouped by series on the Series sort, the plain grid on
// every other sort.
import { fireEvent, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { AuthorPage } from "./GroupPage";
import { PAGE_SIZE } from "../api/library";
import type { BookSummary } from "../api/client";
import { apiError, json, serve, type Req } from "../test/http";
import { book, page } from "../test/data";
import { renderAt } from "../test/render";

const saga = { id: 3, name: "Harbour Saga" };
const list = [
  book({ id: 1, title: "Low Tide", series: { ...saga, index: 1 }, status: "read" }),
  book({ id: 2, title: "Slack Water", series: { ...saga, index: 1.75 }, status: "reading", progress: 0.4 }),
  book({ id: 3, title: "High Tide", series: { ...saga, index: 2 }, status: "dnf" }),
  book({ id: 4, title: "Lamplight", series: { id: 4, name: "Lanterns", index: 1 } }),
  book({ id: 5, title: "Alone" }),
];

function setup(books: (r: Req) => Response = () => json(page(list)), url = "/authors/1") {
  serve({
    "GET /api/authors/1": { id: 1, name: "Ada Example", sortName: "Example, Ada", bookCount: 5, readCount: 1, covers: [] },
    "GET /api/library/counts": { total: 5, status: { want: 2, reading: 1, read: 1, dnf: 1 } },
    "GET /api/books": books,
  });
  return renderAt(<AuthorPage />, { url, path: "/authors/:authorId" });
}

beforeEach(() => Object.defineProperty(window, "scrollY", { value: 0, configurable: true }));

describe("author page by series", () => {
  it("groups the books under their series, with the name linking to it", async () => {
    setup();
    const group = await screen.findByRole("region", { name: "Harbour Saga" });
    expect(within(group).getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual(["/series/3", "/books/1", "/books/2", "/books/3"]);
    expect(within(group).getByText("3 books")).toBeInTheDocument();
    const alone = screen.getByRole("region", { name: "Standalone" });
    expect(within(alone).getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual(["/books/5"]);
    expect(within(alone).getByText("Novel")).toBeInTheDocument();
  });

  it("says each book's place and state, and marks the read and the DNF one with a check", async () => {
    setup();
    await screen.findByText("Low Tide");
    const at = (t: string) => screen.getByTitle(`${t}, Ada Example`);
    expect(at("Low Tide")).toHaveTextContent("Book 1 · Read");
    expect(at("Slack Water")).toHaveTextContent("Book 1.75 · Reading");
    expect(at("High Tide")).toHaveTextContent("Book 2 · DNF");
    const dot = (t: string) => at(t).querySelector(".spath-dot")!;
    expect(dot("Low Tide").querySelector("svg")).not.toBeNull();
    expect(dot("Slack Water")).toHaveTextContent("1.75");
    // DNF is behind you too: a check, while the caption still says DNF.
    expect(dot("High Tide").querySelector("svg")).not.toBeNull();
    expect(dot("Lamplight").querySelector("svg")).toBeNull();
    expect(dot("Lamplight")).toHaveTextContent("1");
  });

  it("shows the plain grid on another sort", async () => {
    setup();
    await screen.findByRole("region", { name: "Harbour Saga" });
    fireEvent.change(screen.getByRole("combobox"), { target: { value: "title" } });
    expect(await screen.findByText("Harbour Saga · 1.75")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Harbour Saga" })).not.toBeInTheDocument();
  });

  it("says when nothing matches", async () => {
    setup(() => json(page([])));
    expect(await screen.findByText("Nothing here")).toBeInTheDocument();
  });

  it("loads all of a long list, and offers to try again when a later page fails", async () => {
    const all: BookSummary[] = Array.from({ length: PAGE_SIZE + 5 }, (_, i) => book({ id: 100 + i, title: `N${i + 1}`, series: { ...saga, index: i + 1 } }));
    let broken = true;
    setup((r) => {
      const offset = Number(r.query.get("offset") ?? 0);
      if (offset > 0 && broken) return apiError(500, "disk on fire");
      return json(page(all.slice(offset, offset + PAGE_SIZE), all.length, offset));
    });
    const alert = await screen.findByRole("alert");
    expect(screen.getByText(`${PAGE_SIZE} books`)).toBeInTheDocument();
    broken = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
    expect(await screen.findByText(`${PAGE_SIZE + 5} books`)).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
