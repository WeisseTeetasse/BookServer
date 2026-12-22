// The home banner: the featured book's author and series lead to their pages, as on the book page.
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Vista } from "./Vista";
import { keys } from "../api/keys";
import { tintOf } from "../library/parts";
import { apiError, deferred, json, sent, serve, type Answer } from "../test/http";
import { book, fullBook, page } from "../test/data";
import { renderAt, testQueryClient } from "../test/render";

const show = (b: Parameters<typeof book>[0]) => {
  serve({
    "GET /api/books": page([book(b)]),
    "GET /api/prefs/web.home.featured": () => apiError(404, "not found"), // never chosen
  });
  renderAt(<Vista />);
};

it("links every author and the series", async () => {
  show({
    id: 7,
    title: "Salt Road",
    status: "reading",
    authors: [{ id: 2, name: "Ada Example" }, { id: 3, name: "Bo Sample" }],
    series: { id: 5, name: "Tide Cycle", index: 3 },
  });
  expect(await screen.findByRole("link", { name: "Ada Example" })).toHaveAttribute("href", "/authors/2");
  expect(screen.getByRole("link", { name: "Bo Sample" })).toHaveAttribute("href", "/authors/3");
  expect(screen.getByRole("link", { name: "Tide Cycle" })).toHaveAttribute("href", "/series/5");
  expect(document.querySelector(".by")).toHaveTextContent("Ada Example, Bo Sample · Tide Cycle 3");
});

it("shows only the author for a book without a series", async () => {
  show({ id: 7, status: "reading", authors: [{ id: 2, name: "Ada Example" }], series: undefined });
  await screen.findByRole("link", { name: "Ada Example" });
  expect(document.querySelector(".by")).toHaveTextContent(/^Ada Example$/);
});

// The list asked for holds the 7 newest books; the chosen one can be older.
describe("the chosen book when 7 newer ones are being read", () => {
  const open = (own: () => Answer, qc = testQueryClient()) => {
    serve({
      "GET /api/books": page(Array.from({ length: 7 }, (_, i) => book({ id: 20 - i, title: `Newer ${i + 1}`, status: "reading" })), 8),
      "GET /api/prefs/web.home.featured": { key: "web.home.featured", value: 3 },
      "GET /api/books/3": own,
    });
    renderAt(<Vista />, { qc });
  };

  it("does not flash the newest book during a slow lookup", async () => {
    const reply = deferred<Response>();
    open(() => reply.promise);
    await waitFor(() => expect(sent("GET", "/api/books/3")).toHaveLength(1));
    expect(screen.queryByRole("heading", { name: "Newer 1" })).toBeNull();
    reply.resolve(json(fullBook({ id: 3, title: "Chosen Long Ago", status: "reading" })));
    expect(await screen.findByRole("heading", { name: "Chosen Long Ago" })).toBeInTheDocument();
  });

  it("stops showing a cached choice after a definitive deletion", async () => {
    const qc = testQueryClient();
    qc.setQueryData(keys.book(3), fullBook({ id: 3, title: "Gone", status: "reading" }));
    open(() => apiError(404, "book not found"), qc);
    await waitFor(() => expect(sent("GET", "/api/books/3")).toHaveLength(1));
    expect(await screen.findByRole("heading", { name: "Newer 1" })).toBeInTheDocument();
    expect(screen.queryByText("Gone")).toBeNull();
  });

  it("is still shown, with the newest ones beside it", async () => {
    open(() => json(fullBook({ id: 3, title: "Chosen Long Ago", status: "reading" })));
    expect(await screen.findByRole("heading", { name: "Chosen Long Ago" })).toBeInTheDocument();
    expect(screen.getAllByTitle(/^Newer/).map((b) => b.title.slice(0, 7))).toEqual(["Newer 1", "Newer 2", "Newer 3", "Newer 4", "Newer 5"]);
  });

  it.each([
    ["is finished", () => json(fullBook({ id: 3, title: "Chosen Long Ago", status: "read" }))],
    ["was deleted", () => apiError(404, "book not found")],
  ])("gives way to the newest one once it %s", async (_what, own) => {
    open(own);
    await waitFor(() => expect(sent("GET", "/api/books/3")).toHaveLength(1));
    expect(await screen.findByRole("heading", { name: "Newer 1" })).toBeInTheDocument();
    expect(screen.queryByText("Chosen Long Ago")).toBeNull();
  });
});

it("opens the reader with the button and the book page with the cover", async () => {
  show({ id: 7, title: "Salt Road", status: "reading", coverColor: "#b8382f" });
  const open = await screen.findByRole("link", { name: "Open book" });
  expect(open).toHaveAttribute("href", "/read/7");
  expect(open).toHaveAttribute("target", "_blank");
  // In the book's colour, the same one its page uses.
  expect(open.style.getPropertyValue("--tint")).toBe(tintOf({ coverColor: "#b8382f" }));
  const cover = screen.getByRole("link", { name: "Salt Road" });
  expect(cover).toHaveAttribute("href", "/books/7");
  expect(cover).not.toHaveAttribute("target");
});
