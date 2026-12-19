// Library filters live in the URL and turn into listBooks / getLibraryCounts query parameters; chips show the counts the API computes.
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { LibraryPage } from "./LibraryPage";
import type { LibraryCounts } from "../api/library";
import { json, sent, serve, type Req } from "../test/http";
import { book, page } from "../test/data";
import { renderAt } from "../test/render";

const counts = (p: Partial<LibraryCounts["status"]> = {}, total?: number): LibraryCounts => {
  const status = { want: 4, reading: 3, read: 3, dnf: 0, ...p };
  return { total: total ?? Object.values(status).reduce((a, b) => a + b, 0), status };
};

const list = (id: number, name: string, own: boolean) => ({ id, name, own, booksCount: 3, ranked: false });

function setup(url: string, opts: { books?: (r: Req) => Response; counts?: LibraryCounts } = {}) {
  serve({
    "GET /api/books": opts.books ?? ((r) => json(page([book({ id: 1, title: "Salt Road" })], 1, Number(r.query.get("offset") ?? 0)))),
    "GET /api/library/counts": opts.counts ?? counts(),
    "GET /api/library/languages": { items: [{ language: "de", bookCount: 2 }, { language: "en", bookCount: 8 }] },
    "GET /api/shelves": { items: [], statuses: [] },
    "POST /api/shelves": (r) => json({ id: 5, sort: "added", order: "desc", bookCount: 0, readCount: 0, covers: [], createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z", ...(r.body as object) }, 201),
    "GET /api/hardcover/lists": { items: [list(7, "Up Next", true), list(8, "Best of SF", false)] },
  });
  const user = userEvent.setup();
  const view = renderAt(<LibraryPage tab="books" />, { url, path: "/library" });
  return { ...view, user };
}

/** The query of the latest book list request for the first page. */
function lastBooksQuery() {
  const r = sent("GET", "/api/books").filter((x) => x.query.get("offset") === "0").at(-1);
  return r ? Object.fromEntries(r.query) : undefined;
}

describe("library filters", () => {
  it("asks for the newest books first when no filter is set", async () => {
    setup("/library");
    await waitFor(() => expect(lastBooksQuery()).toBeDefined());
    expect(lastBooksQuery()).toEqual({ sort: "added", order: "desc", offset: "0", limit: "120" });
  });

  it("turns every filter in the address into the API's parameter names", async () => {
    setup("/library?status=read&rating=4&lang=de&added=30&hclist=7&sort=title&q=sea");
    await waitFor(() => expect(lastBooksQuery()).toBeDefined());
    expect(lastBooksQuery()).toEqual({
      q: "sea",
      sort: "title",
      order: "asc",
      status: "read",
      minRating: "4",
      language: "de",
      addedWithinDays: "30",
      hardcoverListId: "7",
      offset: "0",
      limit: "120",
    });
    // Counts cover every status (they label the status chips), so no status and no sort.
    const c = Object.fromEntries(sent("GET", "/api/library/counts").at(-1)!.query);
    expect(c).toEqual({ q: "sea", minRating: "4", language: "de", addedWithinDays: "30", hardcoverListId: "7" });
  });

  it("shows the counts the server computed on the status chips and hides empty statuses", async () => {
    setup("/library", { counts: counts({ want: 4, reading: 3, read: 5, dnf: 0 }) });
    const chips = await screen.findByRole("radiogroup", { name: "Reading status" });
    await waitFor(() => expect(within(chips).getByRole("radio", { name: /All/ })).toHaveTextContent("12"));
    expect(within(chips).getByRole("radio", { name: /Want to read/ })).toHaveTextContent("4");
    expect(within(chips).getByRole("radio", { name: /^Reading/ })).toHaveTextContent("3");
    expect(within(chips).getAllByRole("radio")).toHaveLength(4); // All + three statuses with books
  });

  it("filters by status from the chips and back to all", async () => {
    const { user, router } = setup("/library");
    const chips = await screen.findByRole("radiogroup", { name: "Reading status" });
    await user.click(await within(chips).findByRole("radio", { name: /^Reading/ }));
    expect(new URLSearchParams(router.state.location.search).get("status")).toBe("reading");
    await waitFor(() => expect(lastBooksQuery()?.status).toBe("reading"));
    expect(within(chips).getByRole("radio", { name: /^Reading/ })).toHaveAttribute("aria-checked", "true");
    await user.click(within(chips).getByRole("radio", { name: /All/ }));
    await waitFor(() => expect(lastBooksQuery()?.status).toBeUndefined());
    expect(router.state.location.search).toBe("");
  });

  it("sorts with each sort's own direction and reverses on request", async () => {
    const { user, router } = setup("/library");
    await waitFor(() => expect(lastBooksQuery()).toBeDefined());
    await user.selectOptions(screen.getByRole("combobox", { name: "Sort by" }), "author");
    await waitFor(() => expect(lastBooksQuery()).toMatchObject({ sort: "author", order: "asc" }));
    await user.click(screen.getByRole("button", { name: "Reverse order" }));
    await waitFor(() => expect(lastBooksQuery()).toMatchObject({ sort: "author", order: "desc" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Sort by" }), "added");
    await waitFor(() => expect(lastBooksQuery()).toMatchObject({ sort: "added", order: "desc" }));
    // Defaults are left out of the address.
    expect(router.state.location.search).toBe("");
  });

  it("shows a random order with one seed for as long as the page is open", async () => {
    const { user, router } = setup("/library");
    await waitFor(() => expect(lastBooksQuery()).toBeDefined());
    await user.selectOptions(screen.getByRole("combobox", { name: "Sort by" }), "random");
    await waitFor(() => expect(lastBooksQuery()?.sort).toBe("random"));
    const seed = lastBooksQuery()!.seed;
    expect(seed).toMatch(/^\d+$/);
    expect(lastBooksQuery()).not.toHaveProperty("order");
    expect(router.state.location.search).toBe("?sort=random");
    // A shuffle has no direction to reverse.
    expect(screen.queryByRole("button", { name: "Reverse order" })).not.toBeInTheDocument();
    // Filtering keeps the shuffle.
    await user.click(await screen.findByRole("radio", { name: /^Reading/ }));
    await waitFor(() => expect(lastBooksQuery()).toMatchObject({ status: "reading", sort: "random", seed }));
  });

  it("finds the same shuffle again on going back, and a new one on a new visit", async () => {
    const { router } = setup("/library?sort=random");
    await waitFor(() => expect(lastBooksQuery()?.seed).toBeDefined());
    const seed = lastBooksQuery()!.seed;
    const visits = () => sent("GET", "/api/books").length;

    await act(() => router.navigate("/books/1"));
    expect(await screen.findByTestId("elsewhere")).toBeInTheDocument();
    await act(() => router.navigate(-1));
    await screen.findByRole("combobox", { name: "Sort by" });
    // The same query as before: answered from the cache or asked again, but never with another seed.
    expect(new Set(sent("GET", "/api/books").map((r) => r.query.get("seed")))).toEqual(new Set([seed]));

    const n = visits();
    await act(() => router.navigate("/books/1"));
    await act(() => router.navigate("/library?sort=random"));
    await waitFor(() => expect(visits()).toBeGreaterThan(n));
    expect(lastBooksQuery()!.seed).not.toBe(seed);
  });

  it("searches the library as you type, a moment later, and keeps it in the address", async () => {
    const { user, router } = setup("/library");
    await waitFor(() => expect(lastBooksQuery()).toBeDefined());
    await user.type(screen.getByRole("searchbox", { name: "Search the library" }), "harbour");
    await waitFor(() => expect(lastBooksQuery()?.q).toBe("harbour"));
    await waitFor(() => expect(new URLSearchParams(router.state.location.search).get("q")).toBe("harbour"));
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Results for “harbour”");
  });

  it("filters by a Hardcover list and saves that as a smart shelf", async () => {
    const { user, router } = setup("/library");
    await user.click(await screen.findByRole("button", { name: "Filters" }));
    const pick = await screen.findByRole("combobox", { name: "On Hardcover list" });
    expect(within(pick).getAllByRole("option").map((o) => o.textContent)).toEqual(["Any or none", "Up Next", "Best of SF (followed)"]);
    await user.selectOptions(pick, "Up Next");
    await waitFor(() => expect(lastBooksQuery()?.hardcoverListId).toBe("7"));
    expect(router.state.location.search).toBe("?hclist=7");
    await user.click(screen.getByRole("button", { name: "Save as shelf" }));
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByRole("combobox", { name: "On Hardcover list" })).toHaveDisplayValue("Up Next");
    await user.type(within(dlg).getByRole("textbox", { name: "Name" }), "Next");
    await user.click(within(dlg).getByRole("button", { name: /Create|Make|Save/ }));
    await waitFor(() => expect(sent("POST", "/api/shelves")[0]?.body).toMatchObject({ name: "Next", kind: "smart", filter: { hardcoverListId: 7 } }));
  });

  it("says so when the chosen Hardcover list is gone", async () => {
    const { user } = setup("/library?hclist=99");
    await user.click(await screen.findByRole("button", { name: /Filters/ }));
    const pick = await screen.findByRole("combobox", { name: "On Hardcover list" });
    await waitFor(() => expect(pick).toHaveDisplayValue("A list that is gone"));
  });

  it("offers to show everything when a filter matches nothing", async () => {
    const { user, router } = setup("/library?status=dnf&rating=5", {
      books: (r) => json(page(r.query.has("status") ? [] : [book({ id: 1 })], r.query.has("status") ? 0 : 1)),
      counts: counts({ dnf: 0 }),
    });
    expect(await screen.findByText("Nothing matches")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Show everything" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
    await waitFor(() => expect(lastBooksQuery()).toEqual({ sort: "added", order: "desc", offset: "0", limit: "120" }));
  });

  it("invites to add books when the library is empty", async () => {
    setup("/library", { books: () => json(page([], 0)), counts: counts({ want: 0, reading: 0, read: 0, dnf: 0 }) });
    expect(await screen.findByText("No books yet")).toBeInTheDocument();
  });
});
