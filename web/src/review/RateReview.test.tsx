// Rating a book finished on the Kobo: OK needs stars and saves them with the
// text, Later keeps the book waiting, Skip drops the question, and nothing
// typed gets lost when saving fails or the page is left.
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";
import type { OwnReview, ReviewItem } from "../api/review";
import { book, fullBook } from "../test/data";
import { apiError, json, sent, serve } from "../test/http";
import { renderAt } from "../test/render";
import { ReviewNavLink } from "./ReviewNavLink";
import { ReviewPage } from "./ReviewPage";

const rate = (id: number, title: string, reason?: string): ReviewItem => ({
  id,
  kind: "reading.rate",
  book: book({ id: id * 10, title, status: "read" }),
  reason,
  actions: ["skip"],
  createdAt: "2026-12-19T08:00:00Z",
});

const form = (p: Partial<OwnReview> = {}): OwnReview => ({
  bookId: 10,
  status: "read",
  text: "",
  spoilers: false,
  state: "none",
  linked: true,
  hardcoverText: "",
  hardcoverSpoilers: false,
  ...p,
});

function setup(items: ReviewItem[], own: Partial<OwnReview> = {}, opts: { failSave?: boolean } = {}) {
  const gone = new Set<number>(); // book ids
  serve((r) => {
    let m: RegExpMatchArray | null;
    if (r.method === "GET" && r.path === "/api/review") {
      const left = items.filter((i) => !gone.has(i.book.id));
      return json({ items: left, total: left.length, byKind: left.length ? { "reading.rate": left.length } : {} });
    }
    if ((m = r.path.match(/^\/api\/books\/(\d+)\/review$/))) {
      if (r.method === "GET") return json(form({ ...own, bookId: Number(m[1]) }));
      if (opts.failSave) return apiError(500, "database is locked");
      gone.add(Number(m[1]));
      return json(form({ bookId: Number(m[1]), state: "pending" }));
    }
    if (r.method === "POST" && (m = r.path.match(/^\/api\/review\/(\d+)\/resolve$/))) {
      gone.add(Number(m[1]) * 10);
      return json({ itemId: Number(m[1]) });
    }
    if (r.method === "GET" && (m = r.path.match(/^\/api\/books\/(\d+)$/))) {
      const b = items.find((i) => i.book.id === Number(m![1]))?.book;
      return b ? json(fullBook(b)) : apiError(404, "book not found");
    }
    return apiError(599, `test: no answer for ${r.method} ${r.path}`);
  });
  const user = userEvent.setup();
  const ui = (
    <>
      <ReviewNavLink />
      <ReviewPage />
    </>
  );
  return { ...renderAt(ui, { url: "/review", path: "/review" }), user };
}

const saved = () => sent("PUT", /^\/api\/books\/\d+\/review$/);
const ok = () => screen.getByRole("button", { name: /^(OK|Saving)/ });
const text = () => screen.getByRole("textbox", { name: /Your review/ });

beforeEach(() => localStorage.clear());

describe("rating a finished book", () => {
  it("needs stars, then sends half stars, text and spoilers together", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")]);
    expect(await screen.findByText("How was it?")).toBeInTheDocument();
    expect(screen.getByTitle("1 waiting for your decision")).toBeInTheDocument(); // the badge
    expect(ok()).toBeDisabled();
    await user.type(text(), "Salt and fog.");
    expect(ok()).toBeDisabled(); // text alone is not enough
    await user.click(screen.getByRole("button", { name: "3.5 stars" }));
    await user.click(screen.getByRole("checkbox", { name: "Contains spoilers" }));
    await user.click(ok());
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    expect(saved()).toHaveLength(1);
    expect(saved()[0].path).toBe("/api/books/10/review");
    expect(saved()[0].body).toEqual({ rating: 3.5, text: "Salt and fog.", spoilers: true, hardcoverText: "" });
    expect(screen.queryByTitle(/waiting for your decision/)).toBeNull();
    expect(localStorage).toHaveLength(0);
  });

  it("the review is optional", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")]);
    await user.click(await screen.findByRole("button", { name: "5 stars" }));
    await user.click(ok());
    await waitFor(() => expect(saved()).toHaveLength(1));
    expect(saved()[0].body).toMatchObject({ rating: 5, text: "" });
  });

  it("starts from the rating and review there are", async () => {
    setup([rate(1, "Quiet Harbour")], { rating: 4.5, text: "Read it twice.", spoilers: true, state: "sent", hardcoverText: "Read it twice." });
    expect(await screen.findByRole("button", { name: "4.5 stars" })).toHaveAttribute("aria-pressed", "true");
    expect(text()).toHaveValue("Read it twice.");
    expect(screen.getByRole("checkbox", { name: "Contains spoilers" })).toBeChecked();
    expect(ok()).toBeEnabled();
  });

  it("Later shows the next book and sends nothing; the text is still there on coming back", async () => {
    const { user } = setup([rate(1, "Quiet Harbour"), rate(2, "Paper Moons")]);
    await screen.findByRole("heading", { name: "Quiet Harbour" });
    await user.type(await screen.findByRole("textbox", { name: /Your review/ }), "Half a thought");
    await user.click(screen.getByRole("button", { name: "Later" }));
    expect(await screen.findByRole("heading", { name: "Paper Moons" })).toBeInTheDocument();
    await waitFor(() => expect(text()).toHaveValue(""));
    await user.click(screen.getByRole("button", { name: "Later" }));
    await screen.findByRole("heading", { name: "Quiet Harbour" });
    await waitFor(() => expect(text()).toHaveValue("Half a thought"));
    expect(saved()).toHaveLength(0);
    expect(sent("POST", /resolve$/)).toHaveLength(0);
    expect(screen.getByText("2 waiting")).toBeInTheDocument();
  });

  it("Skip drops the question without a rating", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")]);
    await user.click(await screen.findByRole("button", { name: /^Skip/ }));
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    expect(sent("POST", "/api/review/1/resolve")[0].body).toMatchObject({ action: "skip" });
    expect(saved()).toHaveLength(0);
  });

  it("keeps the form and says so when saving fails", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")], {}, { failSave: true });
    await user.click(await screen.findByRole("button", { name: "2 stars" }));
    await user.type(text(), "Not lost.");
    await user.click(ok());
    expect(await screen.findByRole("alert")).toHaveTextContent("database is locked");
    expect(text()).toHaveValue("Not lost.");
    expect(ok()).toBeEnabled();
  });

  it("shows both reviews when Hardcover's changed, and sends back the one it showed", async () => {
    const { user } = setup([rate(1, "Quiet Harbour", "hardcoverChanged")], {
      rating: 4,
      text: "Written here.",
      state: "conflict",
      hardcoverText: "Written on the website.",
    });
    expect(await screen.findByText("Which review should stay?")).toBeInTheDocument();
    expect(text()).toHaveValue("Written here.");
    expect(screen.getByText("Written on the website.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Keep Hardcover's/ })).toBeInTheDocument();
    await user.click(ok());
    await waitFor(() => expect(saved()).toHaveLength(1));
    expect(saved()[0].body).toMatchObject({ text: "Written here.", hardcoverText: "Written on the website." });
  });
});
