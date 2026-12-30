// The book page ("Quote" design): figures come from the server and are only
// formatted here; status and rating change in place (optimistic, rolled back
// on failure); progress is shown read-only (it comes from the Kobo); the
// series row marks "This book"; the owner's Hardcover review shows only for a
// Read book; highlights only when there are any.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BookPage } from "./BookPage";
import { tintOf } from "./parts";
import type { Book, BookSummary } from "../api/client";
import { fmtDay, fmtMinutes, fmtPace, type BookRelated, type BookStats } from "../api/bookpage";
import { apiError, deferred, json, noAnswer, sent, serve, write, writes, type Req } from "../test/http";
import { book, fullBook, page } from "../test/data";
import { renderAt } from "../test/render";

type Opts = {
  stats?: Partial<BookStats>;
  related?: BookRelated;
  highlights?: object[];
  patch?: (r: Req) => Response | Promise<Response>;
  url?: string;
  upNext?: object;
  putListened?: (r: Req) => Response | Promise<Response>;
  putUpNext?: (r: Req) => Response | Promise<Response>;
};

function setup(b: Partial<Book> | null, opts: Opts = {}) {
  const server = b && fullBook({ id: 7, title: "Quiet Harbour", authors: [{ id: 2, name: "Ada Example" }], ...b });
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "POST /api/books/delete-preview":
        return json({ linked: false, read: false, books: [{ id: 7, title: "Quiet Harbour", authors: ["Ada Example"] }] });
      case "POST /api/books/delete":
        return json({ deleted: [7], hardcoverQueued: [] });
      case "GET /api/books/7":
        return server ? json(server) : apiError(404, "book not found");
      case "GET /api/books/7/stats":
        return server ? json({ status: server.status, highlights: 0, ...opts.stats }) : apiError(404, "book not found");
      case "GET /api/books/7/related":
        return server ? json(opts.related ?? {}) : apiError(404, "book not found");
      case "PATCH /api/books/7/reading":
        return opts.patch ? opts.patch(r) : json({ ...server, ...(r.body as object) });
      case "GET /api/books":
        return json(page([]));
      case "GET /api/books/7/up-next":
        return json(opts.upNext ?? { on: false, available: false });
      case "PUT /api/books/7/up-next":
      case "DELETE /api/books/7/up-next":
        return opts.putUpNext ? opts.putUpNext(r) : json({ on: r.method === "PUT", available: true });
      case "PUT /api/stats/listened":
        return opts.putListened ? opts.putListened(r) : noAnswer(r);
      case "GET /api/books/7/shelves":
        return json({ items: [] });
      case "GET /api/shelves":
        return json({ items: [] });
      case "GET /api/highlights":
        return json({ items: opts.highlights ?? [], total: opts.highlights?.length ?? 0 });
      case "GET /api/books/7/text-search":
        return json({ query: r.query.get("q"), indexed: true, matches: 0, items: [] });
    }
    return noAnswer(r);
  });
  const user = userEvent.setup();
  const view = renderAt(<BookPage />, { url: opts.url ?? "/books/7", path: "/books/:bookId" });
  return { ...view, user };
}

const thisYear = new Date().getFullYear();
const day = (m: number, d: number) => `${thisYear}-${String(m).padStart(2, "0")}-${String(d).padStart(2, "0")}`;
const banner = () => document.querySelector(".bp-ban") as HTMLElement;

async function openStatusMenu(user: ReturnType<typeof userEvent.setup>) {
  await user.click(within(banner()).getByRole("button", { expanded: false, name: /Want to read|Reading|Read|DNF/ }));
  return screen.getByRole("radiogroup", { name: "Reading status" });
}

const saga = (statuses: Partial<Record<number, Partial<BookSummary>>>, upNextId?: number): BookRelated => ({
  series: {
    id: 3,
    name: "Harbour Saga",
    position: 2,
    upNextId,
    books: [6, 7, 8, 9].map((id, i) => book({ id, title: `Saga ${i + 1}`, series: { id: 3, name: "Harbour Saga", index: i + 1 }, status: "want", ...statuses[id] })),
  },
});

describe("book page", () => {
  it("shows the book, its series place and a link to its author", async () => {
    setup({ status: "want", series: { id: 3, name: "Harbour Saga", index: 2 } }, { related: saga({}) });
    expect(await screen.findByRole("heading", { level: 1, name: "Quiet Harbour" })).toBeInTheDocument();
    expect(within(banner()).getByRole("link", { name: "Ada Example" })).toHaveAttribute("href", "/authors/2");
    expect(within(banner()).getByRole("link", { name: "Harbour Saga" })).toHaveAttribute("href", "/series/3");
    expect(await within(banner()).findByText(/Book 2 of 4/)).toBeInTheDocument();
  });

  it("offers exactly the four reading statuses, want to read first", async () => {
    const { user } = setup({ status: "want" });
    await screen.findByRole("heading", { level: 1 });
    const radios = within(await openStatusMenu(user)).getAllByRole("radio");
    expect(radios.map((r) => r.textContent)).toEqual(["Want to read", "Reading", "Read", "DNF"]);
    expect(radios[0]).toHaveAttribute("aria-checked", "true");
  });

  it("changes the status at once and sends only the status", async () => {
    const answer = deferred<Response>();
    const { user } = setup({ status: "want" }, { patch: () => answer.promise });
    await screen.findByRole("heading", { level: 1 });
    await user.click(within(await openStatusMenu(user)).getByRole("radio", { name: /^Reading/ }));
    expect(within(banner()).getByRole("button", { name: /^Reading/ })).toBeInTheDocument();
    await waitFor(() => expect(sent("PATCH", "/api/books/7/reading")[0]?.body).toEqual({ status: "reading" }));
    answer.resolve(json(fullBook({ id: 7, title: "Quiet Harbour", status: "reading", progress: 0 })));
    // The figures are fetched again for the new status.
    await waitFor(() => expect(sent("GET", "/api/books/7/stats").length).toBeGreaterThan(1));
    expect(writes()).toEqual([write("PATCH", "/api/books/7/reading", { status: "reading" })]);
  });

  it.each([
    ["Want to read", "want", "reading"],
    ["Reading", "reading", "want"],
    ["Read", "read", "want"],
    ["DNF", "dnf", "want"],
  ] as const)("picking %s sends %s once, without rating or progress", async (label, status, before) => {
    const { user } = setup({ status: before, rating: 3, progress: before === "reading" ? 0.4 : undefined });
    await screen.findByRole("heading", { level: 1 });
    await user.click(within(await openStatusMenu(user)).getByRole("radio", { name: label }));
    await waitFor(() => expect(sent("GET", "/api/books/7/stats").length).toBeGreaterThan(1));
    expect(writes()).toEqual([write("PATCH", "/api/books/7/reading", { status })]);
  });

  it("goes back to the old status and says so when the server fails", async () => {
    const { user } = setup({ status: "want" }, { patch: () => apiError(500, "database is locked") });
    await screen.findByRole("heading", { level: 1 });
    await user.click(within(await openStatusMenu(user)).getByRole("radio", { name: /^Reading/ }));
    expect(await screen.findByText(/Could not save: .*database is locked/)).toBeInTheDocument();
    await waitFor(() => expect(within(banner()).getByRole("button", { name: /Want to read/ })).toBeInTheDocument());
    expect(writes()).toHaveLength(1); // not repeated by itself
  });

  it("does not send anything when the current status is picked again", async () => {
    const { user } = setup({ status: "reading", progress: 0.3 });
    await screen.findByRole("heading", { level: 1 });
    await user.click(within(await openStatusMenu(user)).getByRole("radio", { name: /^Reading/ }));
    expect(writes()).toEqual([]);
  });

  it("shows a read in progress with the server's figures and no way to edit progress", async () => {
    setup(
      { status: "reading", progress: 0.58, pageCount: 466 },
      { stats: { progress: 0.58, pageCount: 466, page: 270, pagesLeft: 196, minutesLeft: 250, pagesPerDay: 24.6, days: 11, startedAt: day(12, 8), finishForecast: day(12, 26) } },
    );
    await screen.findByRole("heading", { level: 1 });
    expect(await within(banner()).findByText("Page 270 of 466")).toBeInTheDocument();
    const ban = within(banner());
    expect(ban.getByText("58")).toBeInTheDocument();
    expect(ban.getByText("196").closest(".bp-sc")).toHaveTextContent("196pagesLeft");
    expect(ban.getByText("4 h 10").closest(".bp-sc")).toHaveTextContent("Time left");
    expect(ban.getByText("25").closest(".bp-sc")).toHaveTextContent("p/dayPace");
    expect(ban.getByText("11").closest(".bp-sc")).toHaveTextContent("Day");
    expect(ban.getByText("8 Dec").closest(".bp-sc")).toHaveTextContent("Started");
    expect(ban.getByText("26 Dec").closest(".bp-sc")).toHaveTextContent("Finish forecast");
    expect(ban.getByRole("progressbar", { name: "Progress" })).toHaveAttribute("aria-valuenow", "58");
    // Never "~" or "≈", and no "last read" (owner, rounds 4 and 5).
    expect(banner().textContent).not.toMatch(/[~≈]|last read/i);
    expect(screen.queryByRole("slider")).toBeNull();
    expect(document.querySelector('input[type="range"], input[type="number"]')).toBeNull();
  });

  /** Every figure in the banner as "value|label", in the order shown. */
  const figures = () =>
    [...banner().querySelectorAll(".bp-srow .bp-sc:not(.bp-hero)")].map((c) => `${c.querySelector("b")?.textContent}|${c.querySelector("span")?.textContent}`);

  it("shows a read book's start, length, pace, reading time, pages and highlights", async () => {
    setup(
      { status: "read", pageCount: 466 },
      { stats: { startedAt: day(11, 14), finishedAt: day(11, 27), days: 14, pagesPerDay: 33.3, minutesSpent: 610, pageCount: 466, highlights: 3 } },
    );
    await within(await screen.findByRole("heading", { level: 1 }).then(() => banner())).findByText("Finished");
    expect(figures()).toEqual(["14 Nov|Started", "14days|Start to finish", "33p/day|Pace", "10 h 10|Reading time", "466|Pages", "3|Highlights", "27 Nov|Finished"]);
  });

  it("shows how long a book given up was read, how fast, and since when", async () => {
    setup(
      { status: "dnf", progress: 0.2, pageCount: 300 },
      { stats: { progress: 0.2, page: 60, pageCount: 300, days: 1, pagesPerDay: 8.5, minutesSpent: 95, startedAt: day(10, 3) } },
    );
    expect(await screen.findByText("Page 60 of 300")).toBeInTheDocument();
    expect(figures()).toEqual(["1day|Read for", "8.5p/day|Pace", "1 h 35|Time spent", "3 Oct|Started"]);
  });

  it("says 'Finish by' for a book not started, and shows no date it was added", async () => {
    setup(
      { status: "want", pageCount: 444, series: { id: 3, name: "Harbour Saga", index: 2 }, addedAt: "2026-12-15T10:00:00Z" },
      {
        stats: { pageCount: 444, minutesLeft: 540, daysAtPace: 18, finishForecast: day(1, 5) },
        related: saga({ 6: { status: "reading", progress: 0.37 } }),
      },
    );
    await screen.findByRole("heading", { level: 1 });
    const fin = (await within(banner()).findByText("Finish by")).closest(".bp-sc")!;
    expect(fin).toHaveTextContent("5 Jan");
    const ban = within(banner());
    expect(ban.getByText("444").closest(".bp-sc")).toHaveTextContent("Pages");
    expect(ban.getByText("9 h").closest(".bp-sc")).toHaveTextContent("Reading time");
    expect(ban.getByText("18").closest(".bp-sc")).toHaveTextContent("daysAt your pace");
    expect(await ban.findByText("Book 1, reading now")).toBeInTheDocument();
    expect(ban.getByText("In the series").closest(".bp-sc")).toHaveTextContent("2of 4");
    expect(document.body.textContent).not.toMatch(/start today|added/i);
  });

  it("rates a read book in half stars with big stars, and clicking the current rating clears it", async () => {
    const { user } = setup({ status: "read", rating: 4 }, { stats: { startedAt: day(11, 14), finishedAt: day(11, 27), days: 14 } });
    expect(await screen.findByText("Your rating · 4")).toBeInTheDocument();
    expect(within(banner()).getByText("27 Nov").closest(".bp-sc")).toHaveTextContent("Finished");
    await user.click(within(banner()).getByRole("button", { name: "3.5 stars" }));
    await waitFor(() => expect(sent("PATCH", "/api/books/7/reading")[0]?.body).toEqual({ rating: 3.5 }));
    await screen.findByText("Your rating · 3.5");
    await user.click(within(banner()).getByRole("button", { name: "3.5 stars" }));
    await waitFor(() => expect(sent("PATCH", "/api/books/7/reading")[1]?.body).toEqual({ rating: 0 }));
    expect(await screen.findByText("Rate it")).toBeInTheDocument();
    // 0 clears the rating; leaving it out or null would not.
    expect(writes()).toEqual([
      write("PATCH", "/api/books/7/reading", { rating: 3.5 }),
      write("PATCH", "/api/books/7/reading", { rating: 0 }),
    ]);
  });

  it("marks this book in the series, the one up next, and links the others", async () => {
    setup({ status: "read", series: { id: 3, name: "Harbour Saga", index: 2 } }, { related: saga({ 6: { status: "read", rating: 4.5 }, 8: {} }, 8) });
    const shelf = (await screen.findByText("This book")).closest(".bp-shelf") as HTMLElement;
    expect(within(shelf).getByText("This book").closest(".bp-sb")).toHaveAttribute("aria-current", "page");
    expect(within(shelf).getByText("Up next").closest("a")).toHaveAttribute("href", "/books/8");
    expect(within(shelf).getByText("Read · ★ 4.5")).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/you are here/i);
  });

  it("shows the owner's Hardcover review beside the series for a Read book, spoilers hidden until asked", async () => {
    const { user } = setup(
      { status: "read", rating: 4.5, series: { id: 3, name: "Harbour Saga", index: 2 } },
      {
        stats: { hardcoverUrl: "https://hardcover.app/books/quiet-harbour", review: { text: "Loved it.\n\nThe ending turns.", spoilers: true, reviewedAt: day(11, 29), url: "https://hardcover.app/books/quiet-harbour" } },
        related: { ...saga({}), author: { id: 2, name: "Ada Example", bookCount: 6, groups: [{ name: "Lone Book", books: [book({ id: 20, title: "Lone Book", status: "read" })] }] } },
      },
    );
    const rv = (await screen.findByText("Your review")).closest(".bp-rv") as HTMLElement;
    expect(rv.closest(".bp-rowx")?.querySelector(".bp-series")).not.toBeNull(); // next to the series
    expect(within(rv).getByText("Loved it.")).toBeInTheDocument();
    expect(rv.querySelector(".bp-rv-text")).toHaveClass("hidden");
    expect(within(rv).getByText("Written 29 Nov")).toBeInTheDocument();
    expect(within(rv).getByRole("link", { name: /On Hardcover/ })).toHaveAttribute("href", "https://hardcover.app/books/quiet-harbour");
    await user.click(within(rv).getByRole("button", { name: /Contains spoilers/ }));
    expect(rv.querySelector(".bp-rv-text")).not.toHaveClass("hidden");
    // The author's other books move below the row.
    expect(screen.getByText("More by Ada Example").closest(".bp-rowx")).toBeNull();
    expect(document.querySelector(".bp-piles")).not.toHaveClass("beside"); // nothing to line up with
    expect(screen.getByText("Standalone · Read")).toBeInTheDocument();
  });

  it("never shows a review for a book that is not Read", async () => {
    setup({ status: "reading", progress: 0.2 }, { stats: { review: { text: "Early thoughts", spoilers: false } } });
    await screen.findByRole("heading", { level: 1 });
    await waitFor(() => expect(sent("GET", "/api/books/7/stats").length).toBe(1));
    expect(screen.queryByText("Your review")).toBeNull();
    expect(screen.queryByText("Early thoughts")).toBeNull();
  });

  it("groups more by the author into piles with what is read", async () => {
    setup(
      { status: "want" },
      {
        related: {
          author: {
            id: 2,
            name: "Ada Example",
            bookCount: 9,
            groups: [
              { seriesId: 5, name: "Tide Cycle", books: [book({ id: 30, status: "read" }), book({ id: 31 }), book({ id: 32 })] },
              { seriesId: 6, name: "Shore Duo", books: [book({ id: 33 }), book({ id: 34 })] },
            ],
          },
        },
      },
    );
    expect(await screen.findByText("3 books · 1 read")).toBeInTheDocument();
    expect(screen.getByText("2 books · Want to read")).toBeInTheDocument();
    expect(screen.getByText("Tide Cycle").closest("a")).toHaveAttribute("href", "/series/5");
    expect(screen.getByRole("link", { name: "All 9" })).toHaveAttribute("href", "/authors/2");
  });

  it("lines the piles up with the series row when both share a row", async () => {
    setup(
      { status: "want" },
      { related: { ...saga({}), author: { id: 2, name: "Ada Example", bookCount: 6, groups: [{ name: "Lone Book", books: [book({ id: 20, title: "Lone Book" })] }] } } },
    );
    const piles = (await screen.findByText("More by Ada Example")).closest(".bp-rowx")?.querySelector(".bp-piles");
    expect(piles).toHaveClass("beside");
  });

  it("shows highlights only when there are any", async () => {
    setup({ status: "want" });
    await screen.findByRole("heading", { level: 1 });
    await waitFor(() => expect(sent("GET", "/api/highlights")).toHaveLength(1));
    expect(screen.queryByText("Highlights")).toBeNull();
  });

  it("shows the first highlights with where they are", async () => {
    const hl = (id: number, text: string) => ({ id, bookId: 7, kind: "highlight", text, chapterTitle: `Chapter ${id}`, pageLabel: `${id}0`, pageSource: "estimate", createdAt: "2026-12-01T10:00:00Z" });
    setup({ status: "reading", progress: 0.3 }, { highlights: [hl(1, "First words"), hl(2, "Second words")] });
    expect(await screen.findByText("First words")).toBeInTheDocument();
    expect(screen.getByText("p. ~20 · Chapter 2 · from your Kobo")).toBeInTheDocument();
  });

  it("says which highlights were made in the web reader", async () => {
    const hl = (id: number, source: string) => ({ id, bookId: 7, kind: "highlight", text: `Line ${id}`, chapterTitle: `Chapter ${id}`, source, createdAt: "2026-12-01T10:00:00Z" });
    setup({ status: "reading", progress: 0.3 }, { highlights: [hl(1, "kobo"), hl(2, "web")] });
    expect(await screen.findByText("Chapter 1 · from your Kobo")).toBeInTheDocument();
    expect(screen.getByText("Chapter 2 · from the web reader")).toBeInTheDocument();
  });

  it("links to Hardcover only when the book is linked", async () => {
    setup({ status: "want" }, { stats: { hardcoverUrl: "https://hardcover.app/books/quiet-harbour" } });
    await screen.findByRole("heading", { level: 1 });
    expect(await within(banner()).findByRole("link", { name: /Hardcover/ })).toHaveAttribute("href", "https://hardcover.app/books/quiet-harbour");
  });

  it("has no Hardcover link for an unlinked book", async () => {
    setup({ status: "want" });
    await screen.findByRole("heading", { level: 1 });
    await waitFor(() => expect(sent("GET", "/api/books/7/stats")).toHaveLength(1));
    expect(within(banner()).queryByRole("link", { name: /Hardcover/ })).toBeNull();
  });

  it("downloads the uploaded EPUB only", async () => {
    setup({ status: "want", files: [{ id: 1, format: "epub", size: 1000 }, { id: 2, format: "kepub", size: 1100 }] });
    const dl = await screen.findByRole("link", { name: "Download" });
    expect(dl).toHaveAttribute("href", "/api/books/7/files/epub");
    expect(dl).toHaveAttribute("download");
    expect(screen.queryByRole("link", { name: "KEPUB" })).toBeNull();
  });

  it("offers no download for a book without an EPUB", async () => {
    setup({ status: "want", files: [{ id: 2, format: "kepub", size: 1100 }] });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("link", { name: /Download|KEPUB/ })).toBeNull();
  });

  it("says when the book is not in the library", async () => {
    setup(null);
    expect(await screen.findByText("This book is not in the library")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to the library" })).toHaveAttribute("href", "/library");
  });

  it("opens its search inside the book only when sent with ?find=", async () => {
    setup({ status: "want" }, { url: "/books/7?find=grey%20sea" });
    expect(await screen.findByRole("searchbox", { name: "Search inside this book" })).toHaveValue("grey sea");
    await waitFor(() => expect(sent("GET", "/api/books/7/text-search")[0]?.query.get("q")).toBe("grey sea"));
  });

  it("has no search inside the book otherwise", async () => {
    setup({ status: "want" });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("searchbox", { name: "Search inside this book" })).toBeNull();
  });
});

// Pass-2 review: BS-51 (the highlights count), BS-54 (a short review clipped
// with no way to read it) and BS-55 (a revealed spoiler carried to the next book).
describe("book page, pass-2 fixes", () => {
  afterEach(() => vi.restoreAllMocks());

  /** Pretends the browser laid out `selector` with this much text and room. */
  function layout(selector: string, scroll: number, client: number) {
    const real = {
      s: Object.getOwnPropertyDescriptor(Element.prototype, "scrollHeight")!,
      c: Object.getOwnPropertyDescriptor(Element.prototype, "clientHeight")!,
    };
    vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(function (this: Element) {
      return this.matches(selector) ? scroll : (real.s.get!.call(this) as number);
    });
    vi.spyOn(Element.prototype, "clientHeight", "get").mockImplementation(function (this: Element) {
      return this.matches(selector) && !this.classList.contains("all") ? client : this.matches(selector) ? scroll : (real.c.get!.call(this) as number);
    });
  }

  const readBook = (review: { text: string; spoilers: boolean }) =>
    setup({ status: "read", rating: 4 }, { stats: { review } });

  it("offers Read all for a short review whose text the clamp cuts off (BS-54)", async () => {
    layout(".bp-rv-text", 300, 190); // two short paragraphs, but long lines in a narrow column
    const { user } = readBook({ text: "Short one.\n\nAnother short one.", spoilers: false });
    const rv = (await screen.findByText("Your review")).closest(".bp-rv") as HTMLElement;
    await user.click(await within(rv).findByRole("button", { name: "Read all" }));
    expect(rv.querySelector(".bp-rv-text")).toHaveClass("all");
    await user.click(within(rv).getByRole("button", { name: "Show less" }));
    expect(rv.querySelector(".bp-rv-text")).not.toHaveClass("all");
    expect(within(rv).getByRole("button", { name: "Read all" })).toBeInTheDocument();
  });

  it("has no Read all when the whole review fits, however long it is (BS-54)", async () => {
    layout(".bp-rv-text", 190, 190);
    readBook({ text: Array.from({ length: 4 }, (_, i) => `Paragraph ${i} ${"word ".repeat(60)}`).join("\n\n"), spoilers: false });
    const rv = (await screen.findByText("Your review")).closest(".bp-rv") as HTMLElement;
    expect(within(rv).queryByRole("button", { name: "Read all" })).toBeNull();
  });

  it("offers Read all for a clipped spoiler review only once it is shown (BS-54)", async () => {
    layout(".bp-rv-text", 300, 190);
    const { user } = readBook({ text: "Short.\n\nThe twist.", spoilers: true });
    const rv = (await screen.findByText("Your review")).closest(".bp-rv") as HTMLElement;
    expect(within(rv).queryByRole("button", { name: "Read all" })).toBeNull();
    await user.click(within(rv).getByRole("button", { name: /Contains spoilers/ }));
    expect(within(rv).getByRole("button", { name: "Read all" })).toBeInTheDocument();
  });

  it("hides the next book's spoilers again after one was revealed (BS-55)", async () => {
    const review = (id: number) => ({ text: `Spoiler for ${id}.`, spoilers: true });
    const sagaOf = (id: number): BookRelated => ({
      series: {
        id: 3,
        name: "Harbour Saga",
        position: id - 6,
        books: [7, 8].map((x) => book({ id: x, title: `Saga ${x}`, series: { id: 3, name: "Harbour Saga", index: x - 6 }, status: "read" })),
      },
    });
    serve((r) => {
      const m = r.path.match(/^\/api\/books\/(\d+)(\/stats|\/related|\/shelves|\/up-next)?$/);
      if (r.method === "GET" && m) {
        const id = Number(m[1]);
        if (m[2] === "/stats") return json({ status: "read", highlights: 0, review: review(id) });
        if (m[2] === "/related") return json(sagaOf(id));
        if (m[2] === "/shelves") return json({ items: [] });
        if (m[2] === "/up-next") return json({ on: false, available: false });
        return json(fullBook({ id, title: `Saga ${id}`, status: "read", series: { id: 3, name: "Harbour Saga", index: id - 6 } }));
      }
      if (r.method === "GET" && r.path === "/api/highlights") return json({ items: [], total: 0 });
      if (r.method === "GET" && r.path === "/api/shelves") return json({ items: [] });
      return noAnswer(r);
    });
    const user = userEvent.setup();
    renderAt(<BookPage />, { url: "/books/7", path: "/books/:bookId" });
    let rv = (await screen.findByText("Your review")).closest(".bp-rv") as HTMLElement;
    await user.click(await within(rv).findByRole("button", { name: /Contains spoilers/ }));
    expect(rv.querySelector(".bp-rv-text")).not.toHaveClass("hidden");

    await user.click(within(document.querySelector(".bp-shelf") as HTMLElement).getByRole("link", { name: /Saga 8/ }));
    await screen.findByRole("heading", { level: 1, name: "Saga 8" });
    rv = (await screen.findByText("Spoiler for 8.")).closest(".bp-rv") as HTMLElement;
    expect(rv.querySelector(".bp-rv-text")).toHaveClass("hidden");
    expect(within(rv).getByRole("button", { name: /Contains spoilers/ })).toBeInTheDocument();
  });

  const hl = (id: number) => ({ id, bookId: 7, kind: id % 5 ? "highlight" : "note", text: `Quote ${id}`, createdAt: "2026-12-01T10:00:00Z" });

  it("asks only for highlights and notes, and counts them all (BS-51)", async () => {
    setup({ status: "reading", progress: 0.3 }, { highlights: [1, 2, 3, 4, 5].map(hl) });
    expect(await screen.findByRole("button", { name: "All 5" })).toBeInTheDocument();
    const q = sent("GET", "/api/highlights")[0].query;
    expect(q.getAll("kinds").sort()).toEqual(["highlight", "note"]);
    expect(q.get("bookId")).toBe("7");
  });

  it("names the server's count and loads the rest when asked for all (BS-51)", async () => {
    const all = Array.from({ length: 230 }, (_, i) => hl(i + 1));
    serve((r) => {
      switch (`${r.method} ${r.path}`) {
        case "GET /api/books/7":
          return json(fullBook({ id: 7, title: "Quiet Harbour", status: "reading", progress: 0.3 }));
        case "GET /api/books/7/stats":
          return json({ status: "reading", highlights: 230 });
        case "GET /api/books/7/related":
          return json({});
        case "GET /api/books/7/up-next":
          return json({ on: false, available: false });
        case "GET /api/books/7/shelves":
        case "GET /api/shelves":
          return json({ items: [] });
        case "GET /api/highlights": {
          const off = Number(r.query.get("offset") ?? 0);
          const lim = Number(r.query.get("limit"));
          return json({ items: all.slice(off, off + lim), total: all.length });
        }
      }
      return noAnswer(r);
    });
    const user = userEvent.setup();
    renderAt(<BookPage />, { url: "/books/7", path: "/books/:bookId" });
    await user.click(await screen.findByRole("button", { name: "All 230" }));
    expect(await screen.findByText("Quote 230")).toBeInTheDocument();
    expect(document.querySelectorAll(".bp-q")).toHaveLength(230);
    expect(sent("GET", "/api/highlights").map((r) => r.query.get("offset") ?? "0")).toEqual(["0", "200"]);
  });
});

describe("book page: Up next", () => {
  const pill = async () => {
    await screen.findByRole("heading", { level: 1 });
    return within(banner()).findByRole("button", { name: "Up next" });
  };

  it("puts the book on the list at once, and takes it off again", async () => {
    const answer = deferred<Response>();
    const { user } = setup({ status: "want" }, { upNext: { on: false, available: true }, putUpNext: (r) => (r.method === "PUT" ? answer.promise : json({ on: false, available: true })) });
    expect(await pill()).toHaveAttribute("aria-pressed", "false");
    await user.click(await pill());
    await waitFor(async () => expect(await pill()).toHaveAttribute("aria-pressed", "true")); // before the answer
    answer.resolve(json({ on: true, available: true }));
    await waitFor(async () => expect(await pill()).toBeEnabled());
    await user.click(await pill());
    await waitFor(async () => expect(await pill()).toHaveAttribute("aria-pressed", "false"));
    expect(writes().map((w) => `${w.method} ${w.path}`)).toEqual(["PUT /api/books/7/up-next", "DELETE /api/books/7/up-next"]);
  });

  it.each([
    ["link", /once the book is matched on Hardcover/],
    ["hardcover", /it is tried again/],
  ])("says what a change waits for (%s)", async (waiting, text) => {
    setup({ status: "want" }, { upNext: { on: true, available: true, waiting } });
    expect(await pill()).toHaveAttribute("aria-pressed", "true");
    expect(within(banner()).getByText(text)).toBeInTheDocument();
  });

  it("goes back and says why when the server refuses", async () => {
    const { user } = setup({ status: "want" }, { upNext: { on: false, available: true }, putUpNext: () => apiError(409, "there is no list called “Up next”") });
    await user.click(await pill());
    expect(await within(banner()).findByText("Could not save: there is no list called “Up next”")).toBeInTheDocument();
    await waitFor(async () => expect(await pill()).toHaveAttribute("aria-pressed", "false"));
  });

  it("is not there when the server says it cannot be used, and asks again after a status change", async () => {
    const { user } = setup({ status: "want" }, { upNext: { on: false, available: false } });
    await screen.findByRole("heading", { level: 1 });
    await waitFor(() => expect(sent("GET", "/api/books/7/up-next")).toHaveLength(1));
    expect(within(banner()).queryByRole("button", { name: "Up next" })).toBeNull();
    await user.click(within(await openStatusMenu(user)).getByRole("radio", { name: /^Reading/ }));
    await waitFor(() => expect(sent("GET", "/api/books/7/up-next").length).toBeGreaterThan(1));
  });

  it("no longer offers the shelf picker", async () => {
    setup({ status: "want" }, { upNext: { on: false, available: true } });
    await pill();
    expect(within(banner()).queryByRole("button", { name: "Shelf" })).toBeNull();
  });
});

describe("book page formatting", () => {
  it("writes times as hours and minutes", () => {
    expect(fmtMinutes(250)).toBe("4 h 10");
    expect(fmtMinutes(540)).toBe("9 h");
    expect(fmtMinutes(45)).toBe("45 min");
    expect(fmtMinutes(0.2)).toBe("1 min");
  });

  it("writes days short, with the year only when it is another year", () => {
    const now = new Date(2026, 11, 18);
    expect(fmtDay("2026-12-08", now)).toBe("8 Dec");
    expect(fmtDay("2027-01-05", now)).toBe("5 Jan 2027");
  });

  it("writes pace in whole pages, with one decimal below ten", () => {
    expect(fmtPace(24.6)).toBe("25");
    expect(fmtPace(7.25)).toBe("7.3");
  });

  it("tints the page with the most colourful cover colour, never near white or black", () => {
    // The most colourful swatch, not the dullest mid-tone (Golden Son: gold, not brown).
    expect(tintOf({ coverPalette: ["#000000", "#050303", "#dead4c", "#2e1e13", "#684e2c"] })).toBe("hsl(40 69% 42%)");
    // Already dark enough: kept as it is.
    expect(tintOf({ coverColor: "#b8382f" })).toBe("hsl(4 59% 42%)");
    // Only white, black or grey: a neutral ink.
    expect(tintOf({ coverPalette: ["#fefefe", "#020202"] })).toBe("#5d594f");
    expect(tintOf({ coverPalette: ["#808080", "#7a7a7a"] })).toBe("#5d594f");
  });
});

it("deletes from the book page through the shared confirmation", async () => {
  const { user, router } = setup({});
  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(await screen.findByRole("button", { name: "Delete permanently" }));
  await screen.findByTestId("elsewhere");
  expect(router.state.location.pathname).toBe("/library");
  expect(sent("POST", "/api/books/delete").map(r => r.body)).toEqual([{ bookIds: [7] }]);
});

describe("Open book", () => {
  const kepub = [{ id: 1, format: "epub" }, { id: 2, format: "kepub" }] as Book["files"];

  it.each(["want", "reading", "read", "dnf"] as const)("opens the reader in its own window, with the same words for a book marked %s", async (status) => {
    setup({ status, files: kepub });
    const open = await screen.findByRole("link", { name: "Open book" });
    expect(open).toHaveAttribute("href", "/read/7");
    expect(open).toHaveAttribute("target", "_blank");
  });

  it("is not there while the book has no KEPUB", async () => {
    setup({ status: "reading", files: kepub!.slice(0, 1) });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("link", { name: "Open book" })).toBeNull();
    // The progress line stays as it was.
    expect(within(banner()).getByRole("progressbar", { name: "Progress" })).toBeInTheDocument();
  });
});

describe("book page: Listened", () => {
  const pill = async () => {
    await screen.findByRole("heading", { level: 1 });
    return within(banner()).findByRole("button", { name: "Listened" });
  };

  it("corrects the server's guess at once", async () => {
    const stats: Partial<BookStats> = { listened: true };
    const answer = deferred<Response>();
    const { user } = setup({ status: "read" }, { stats, putListened: () => answer.promise });
    expect(await pill()).toHaveAttribute("aria-pressed", "true");
    await user.click(await pill());
    await waitFor(async () => expect(await pill()).toHaveAttribute("aria-pressed", "false")); // before the answer
    expect(writes()).toEqual([write("PUT", "/api/stats/listened", { bookId: 7, listened: false })]);
    stats.listened = false;
    answer.resolve(new Response(null, { status: 204 }));
    await waitFor(async () => expect(await pill()).toBeEnabled());
  });

  it("goes back and says why when it is not saved", async () => {
    const { user } = setup({ status: "read" }, { stats: { listened: false }, putListened: () => apiError(500, "disk full") });
    await user.click(await pill());
    expect(await within(banner()).findByText("Could not save: disk full")).toBeInTheDocument();
    expect(await pill()).toHaveAttribute("aria-pressed", "false");
  });

  it("is only there for books that are read", async () => {
    setup({ status: "reading" });
    await screen.findByRole("heading", { level: 1 });
    await waitFor(() => expect(sent("GET", "/api/books/7/stats")).toHaveLength(1));
    expect(within(banner()).queryByRole("button", { name: "Listened" })).toBeNull();
  });
});
