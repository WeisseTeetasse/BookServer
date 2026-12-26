// An uncertain Hardcover match on the review page: the best candidate is
// picked when it is a fair guess (score >= 0.5), any candidate or search
// result can be linked, and "Not on Hardcover" sends noMatch.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ReviewPage } from "./ReviewPage";
import type { HardcoverBook, HardcoverCandidate, ReviewItem } from "../api/review";
import { json, noAnswer, sent, serve, write, writes } from "../test/http";
import { book, fullBook } from "../test/data";
import { renderAt } from "../test/render";

const hc = (id: number, title: string, p: Partial<HardcoverBook> = {}): HardcoverBook => ({
  id,
  title,
  authors: ["Ada Example"],
  libraryBookIds: [],
  ...p,
});
const cand = (b: HardcoverBook, score: number, p: Partial<HardcoverCandidate> = {}): HardcoverCandidate => ({
  book: b,
  score,
  reasons: [],
  byIsbn: false,
  ...p,
});

const ITEM: ReviewItem = {
  id: 9,
  kind: "hardcover.match",
  book: book({ id: 70, title: "The Lighthouse" }),
  reason: "uncertain",
  actions: ["link", "noMatch"],
  createdAt: "2026-12-17T10:00:00Z",
};

function setup(candidates: HardcoverCandidate[], search: HardcoverBook[] = [], item: ReviewItem = ITEM) {
  serve((r) => {
    if (r.method === "GET" && r.path === "/api/review")
      return json({ items: [item], total: 1, byKind: { [item.kind]: 1 } });
    if (r.method === "GET" && r.path === "/api/books/70") return json(fullBook({ ...item.book, isbn: "9780306406157" }));
    if (r.method === "GET" && r.path === "/api/hardcover/matches/70")
      return json({ bookId: 70, state: "review", score: candidates[0]?.score ?? 0, method: "search", candidates, updatedAt: "2026-12-17T10:00:00Z" });
    if (r.method === "GET" && r.path === "/api/hardcover/search") return json({ items: search });
    if (r.method === "POST" && r.path === "/api/review/9/resolve") return json({ id: 9 });
    return noAnswer(r);
  });
  const user = userEvent.setup();
  renderAt(<ReviewPage />, { url: "/review", path: "/review" });
  return { user };
}

const candidates = () => screen.findByRole("radiogroup", { name: "Candidates" });
const linkButton = () => screen.getByRole("button", { name: /^(Link to|Pick a book)/ });
const resolved = () => sent("POST", "/api/review/9/resolve");

describe("Hardcover match review", () => {
  it("shows the library book and Hardcover's candidates with their scores", async () => {
    setup([cand(hc(501, "The Lighthouse"), 0.72), cand(hc(502, "Lighthouse Keeping"), 0.41)]);
    const group = await candidates();
    const rows = within(group).getAllByRole("radio");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent("72 %");
    expect(rows[1]).toHaveTextContent("41 %");
    expect(await screen.findByText("9780306406157")).toBeInTheDocument(); // the book's ISBN, from its details
  });

  it("picks the best candidate when it is a fair guess and links it", async () => {
    const { user } = setup([cand(hc(501, "The Lighthouse"), 0.72), cand(hc(502, "Lighthouse Keeping"), 0.41)]);
    const group = await candidates();
    await waitFor(() => expect(within(group).getAllByRole("radio")[0]).toHaveAttribute("aria-checked", "true"));
    expect(linkButton()).toHaveTextContent("Link to “The Lighthouse”");
    await user.click(linkButton());
    await waitFor(() => expect(resolved()).toHaveLength(1));
    expect(writes()).toEqual([write("POST", "/api/review/9/resolve", { action: "link", choice: 501 })]);
  });

  it("picks nothing for a weak best candidate; clicking one picks it", async () => {
    const { user } = setup([cand(hc(501, "Lights Out"), 0.3), cand(hc(502, "Lighthouse Keeping"), 0.2)]);
    const group = await candidates();
    expect(linkButton()).toBeDisabled();
    expect(linkButton()).toHaveTextContent("Pick a book to link");
    await user.click(within(group).getAllByRole("radio")[1]);
    expect(within(group).getAllByRole("radio")[1]).toHaveAttribute("aria-checked", "true");
    await user.click(linkButton());
    await waitFor(() => expect(resolved()[0]?.body).toEqual({ action: "link", choice: 502 }));
  });

  it("double-click links a row directly", async () => {
    const { user } = setup([cand(hc(501, "Lights Out"), 0.3), cand(hc(502, "Lighthouse Keeping"), 0.2)]);
    const group = await candidates();
    await user.dblClick(within(group).getAllByRole("radio")[1]);
    await waitFor(() => expect(resolved()).toHaveLength(1));
    expect(writes()).toEqual([write("POST", "/api/review/9/resolve", { action: "link", choice: 502 })]); // once, not per click
  });

  it("Not on Hardcover sends noMatch", async () => {
    const { user } = setup([cand(hc(501, "Lights Out"), 0.3)]);
    await candidates();
    await user.click(screen.getByRole("button", { name: /Not on Hardcover/ }));
    await waitFor(() => expect(resolved()).toHaveLength(1));
    // null is the contract's "none of them"; leaving choice out is not the same.
    expect(writes()).toEqual([write("POST", "/api/review/9/resolve", { action: "noMatch", choice: null })]);
  });

  it("searches Hardcover, leaves out books already listed, and links a result", async () => {
    const { user } = setup(
      [cand(hc(501, "Lights Out"), 0.3)],
      [hc(501, "Lights Out"), hc(777, "The Lighthouse", { releaseYear: 2001, pages: 320 })],
    );
    await candidates();
    await user.type(screen.getByPlaceholderText(/Search Hardcover/), "lighthouse");
    const results = await screen.findByRole("radiogroup", { name: "Search results" });
    expect(sent("GET", "/api/hardcover/search").at(-1)?.query.get("q")).toBe("lighthouse");
    const rows = within(results).getAllByRole("radio");
    expect(rows).toHaveLength(1); // 501 is a candidate already
    expect(rows[0]).toHaveTextContent("Ada Example · 2001 · 320 pages");
    await user.click(rows[0]);
    await user.click(linkButton());
    await waitFor(() => expect(resolved()[0]?.body).toEqual({ action: "link", choice: 777 }));
  });

  it("says when the search finds nothing new", async () => {
    const { user } = setup([cand(hc(501, "Lights Out"), 0.3)], [hc(501, "Lights Out")]);
    await candidates();
    await user.type(screen.getByPlaceholderText(/Search Hardcover/), "lights");
    expect(await screen.findByText("Nothing else found for “lights”.")).toBeInTheDocument();
  });

  it("warns when a candidate is linked to another book of yours, and marks a printed ISBN", async () => {
    setup([cand(hc(501, "The Lighthouse", { libraryBookIds: [70, 12] }), 0.6, { byIsbn: true, isbnSource: "printed" })]);
    const group = await candidates();
    expect(within(group).getByText("Already linked to another book of yours")).toBeInTheDocument();
    expect(within(group).getByText("ISBN printed in the book")).toBeInTheDocument();
  });

  it("does not warn when the only link is this very book", async () => {
    setup([cand(hc(501, "The Lighthouse", { libraryBookIds: [70] }), 0.6)]);
    const group = await candidates();
    expect(within(group).queryByText("Already linked to another book of yours")).toBeNull();
  });

  it("suggests the entry a merged one went into, and links it", async () => {
    const gone = { ...ITEM, kind: "hardcover.gone", reason: "merged", actions: ["link", "keep"] };
    const { user } = setup([cand(hc(501, "The Lighthouse"), 1, { reasons: ["merged"] })], [], gone);
    const group = await candidates();
    expect(screen.getByText("Hardcover merged this book’s entry into another one.")).toBeInTheDocument();
    expect(within(group).getByText("Replaces the old entry")).toBeInTheDocument();
    expect(within(group).queryByText("100 %")).toBeNull();
    expect(screen.getByRole("button", { name: /^Hardcover/ })).toHaveTextContent("1"); // the filter counts it
    await user.click(linkButton());
    await waitFor(() => expect(resolved()).toHaveLength(1));
    expect(writes()).toEqual([write("POST", "/api/review/9/resolve", { action: "link", choice: 501 })]);
  });

  it("a deleted entry: the old one is not offered again, and the book can stay as it is", async () => {
    const gone = { ...ITEM, kind: "hardcover.gone", reason: "deleted", actions: ["link", "keep"] };
    const { user } = setup([], [hc(500, "Old entry", { libraryBookIds: [70] }), hc(777, "The Lighthouse")], gone);
    expect(await screen.findByText("This book’s entry on Hardcover is gone.")).toBeInTheDocument();
    await user.type(await screen.findByPlaceholderText(/Search Hardcover/), "lighthouse");
    const results = await screen.findByRole("radiogroup", { name: "Search results" });
    expect(within(results).getAllByRole("radio")).toHaveLength(1);
    expect(screen.queryByRole("button", { name: /Not on Hardcover/ })).toBeNull();
    await user.click(screen.getByRole("button", { name: /Keep as it is/ }));
    await waitFor(() => expect(resolved()).toHaveLength(1));
    expect(writes()).toEqual([write("POST", "/api/review/9/resolve", { action: "keep", choice: null })]);
  });

  it("with nothing found, says so and offers the search", async () => {
    setup([], [], { ...ITEM, reason: "notFound" });
    expect(await screen.findByText("Hardcover found nothing that fits.")).toBeInTheDocument();
    expect(await screen.findByText("No candidates. Search for it below.")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Search Hardcover by title, author, ISBN or link")).toBeInTheDocument();
  });
});
