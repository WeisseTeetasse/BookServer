// The book page: four reading statuses changed in place (optimistic, rolled back on failure), rating with half stars, progress shown read-only (it comes from the Kobo).
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { BookPage } from "./BookPage";
import type { Book } from "../api/client";
import { apiError, deferred, json, sent, serve, type Req } from "../test/http";
import { fullBook, page } from "../test/data";
import { renderAt } from "../test/render";

function setup(b: Partial<Book> | null, opts: { patch?: (r: Req) => Response | Promise<Response>; url?: string } = {}) {
  const server = b && fullBook({ id: 7, title: "Quiet Harbour", authors: [{ id: 2, name: "Ada Example" }], ...b });
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "GET /api/books/7":
        return server ? json(server) : apiError(404, "book not found");
      case "PATCH /api/books/7/reading":
        return opts.patch ? opts.patch(r) : json({ ...server, ...(r.body as object) });
      case "GET /api/books":
        return json(page([]));
      case "GET /api/books/7/shelves":
        return json({ items: [] });
      case "GET /api/highlights":
        return json({ items: [], total: 0 });
      case "GET /api/books/7/text-search":
        return json({ query: r.query.get("q"), indexed: true, matches: 0, items: [] });
    }
    return apiError(599, `test: no answer for ${r.method} ${r.path}`);
  });
  const user = userEvent.setup();
  const view = renderAt(<BookPage />, { url: opts.url ?? "/books/7", path: "/books/:bookId" });
  return { ...view, user };
}

const statusGroup = () => screen.getByRole("radiogroup", { name: "Reading status" });

describe("book page", () => {
  it("shows the book with links to its author", async () => {
    setup({ status: "want" });
    expect(await screen.findByRole("heading", { level: 1, name: "Quiet Harbour" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Ada Example" })).toHaveAttribute("href", "/authors/2");
  });

  it("offers exactly the four reading statuses, want to read first", async () => {
    setup({ status: "want" });
    await screen.findByRole("heading", { level: 1 });
    const radios = within(statusGroup()).getAllByRole("radio");
    expect(radios).toHaveLength(4);
    expect(radios[0]).toHaveTextContent("Want to read");
    expect(radios[1]).toHaveTextContent("Reading");
    // dnf is shown as "DNF" (decided with the four statuses, commit 0bac81b).
    expect(radios[3]).toHaveTextContent("DNF");
    expect(radios[0]).toHaveAttribute("aria-checked", "true");
  });

  it("changes the status at once and sends only the status", async () => {
    const answer = deferred<Response>();
    const { user } = setup({ status: "want" }, { patch: () => answer.promise });
    await screen.findByRole("heading", { level: 1 });
    await user.click(within(statusGroup()).getByRole("radio", { name: /^Reading/ }));
    expect(within(statusGroup()).getByRole("radio", { name: /^Reading/ })).toHaveAttribute("aria-checked", "true");
    await waitFor(() => expect(sent("PATCH", "/api/books/7/reading")[0]?.body).toEqual({ status: "reading" }));
    answer.resolve(json(fullBook({ id: 7, title: "Quiet Harbour", status: "reading", progress: 0 })));
  });

  it("goes back to the old status and says so when the server fails", async () => {
    const { user } = setup({ status: "want" }, { patch: () => apiError(500, "database is locked") });
    await screen.findByRole("heading", { level: 1 });
    await user.click(within(statusGroup()).getByRole("radio", { name: /^Reading/ }));
    expect(await screen.findByText(/Could not save: .*database is locked/)).toBeInTheDocument();
    await waitFor(() =>
      expect(within(statusGroup()).getByRole("radio", { name: /Want to read/ })).toHaveAttribute("aria-checked", "true"),
    );
  });

  it("does not send anything when the current status is clicked again", async () => {
    const { user } = setup({ status: "reading", progress: 0.3 });
    await screen.findByRole("heading", { level: 1 });
    await user.click(within(statusGroup()).getByRole("radio", { name: /^Reading/ }));
    expect(sent("PATCH", "/api/books/7/reading")).toHaveLength(0);
  });

  it("shows progress from the Kobo but offers no way to edit it", async () => {
    setup({ status: "reading", progress: 0.42, pageCount: 300 });
    const bar = await screen.findByRole("progressbar", { name: "Progress" });
    expect(bar).toHaveAttribute("aria-valuenow", "42");
    expect(screen.getByText("42 %")).toBeInTheDocument();
    expect(screen.getByText(/Page 126 of 300/)).toBeInTheDocument();
    expect(screen.getByText(/from your Kobo/)).toBeInTheDocument();
    expect(screen.queryByRole("slider")).toBeNull();
    expect(screen.queryByRole("spinbutton")).toBeNull();
    expect(document.querySelector('input[type="range"], input[type="number"]')).toBeNull();
  });

  it("rates in half stars, and clicking the current rating clears it", async () => {
    const { user } = setup({ status: "read", rating: 4 });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.getByText("4 of 5")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "3.5 stars" }));
    await waitFor(() => expect(sent("PATCH", "/api/books/7/reading")[0]?.body).toEqual({ rating: 3.5 }));
    await screen.findByText("3.5 of 5");
    await user.click(screen.getByRole("button", { name: "3.5 stars" }));
    await waitFor(() => expect(sent("PATCH", "/api/books/7/reading")[1]?.body).toEqual({ rating: 0 }));
    await waitFor(() => expect(screen.queryByText(/of 5$/)).toBeNull());
  });

  it("says when the book is not in the library", async () => {
    setup(null);
    expect(await screen.findByText("This book is not in the library")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to the library" })).toHaveAttribute("href", "/library");
  });

  it("opens its search inside the book with ?find=", async () => {
    setup({ status: "want" }, { url: "/books/7?find=grey%20sea" });
    expect(await screen.findByRole("searchbox", { name: "Search inside this book" })).toHaveValue("grey sea");
    await waitFor(() => expect(sent("GET", "/api/books/7/text-search")[0]?.query.get("q")).toBe("grey sea"));
  });
});
