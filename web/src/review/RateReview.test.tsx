// Rating a book finished on the Kobo: OK needs stars and saves them with the
// text, Later keeps the book waiting, Skip drops the question, and nothing
// typed gets lost when saving fails or the page is left.
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";
import type { OwnReview, ReviewItem } from "../api/review";
import type { components } from "../api/schema";
import { book, fullBook } from "../test/data";
import { apiError, deferred, json, noAnswer, sent, serve, write, writes } from "../test/http";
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

function setup(items: ReviewItem[], own: Partial<OwnReview> = {}, opts: { failSave?: boolean; failSkip?: boolean; save?: () => Promise<Response>; skip?: (itemId: number) => Promise<unknown> } = {}) {
  const gone = new Set<number>(); // book ids
  serve((r) => {
    let m: RegExpMatchArray | null;
    if (r.method === "GET" && (r.path === "/api/review" || r.path === "/api/review/counts")) {
      const left = items.filter((i) => !gone.has(i.book.id));
      const counts = { total: left.length, byKind: left.length ? { "reading.rate": left.length } : {} };
      return json(r.path === "/api/review" ? { items: left, ...counts } : counts);
    }
    if ((m = r.path.match(/^\/api\/books\/(\d+)\/review$/))) {
      if (r.method === "GET") return json(form({ ...own, bookId: Number(m[1]) }));
      if (r.method !== "PUT") return noAnswer(r);
      if (opts.save) return opts.save();
      if (opts.failSave) return apiError(500, "database is locked");
      gone.add(Number(m[1]));
      return json(form({ bookId: Number(m[1]), state: "pending" }));
    }
    if (r.method === "POST" && (m = r.path.match(/^\/api\/review\/(\d+)\/resolve$/))) {
      if (opts.failSkip) return apiError(500, "database is locked");
      const itemId = Number(m[1]);
      const done = () => (gone.add(itemId * 10), json({ itemId }));
      return opts.skip ? opts.skip(itemId).then(done) : done();
    }
    if (r.method === "GET" && (m = r.path.match(/^\/api\/books\/(\d+)$/))) {
      const b = items.find((i) => i.book.id === Number(m![1]))?.book;
      return b ? json(fullBook(b)) : apiError(404, "book not found");
    }
    return noAnswer(r);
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
/** The whole save request; the type is the contract's (api/openapi.yaml). */
const put = (body: components["schemas"]["OwnReviewInput"]) => write("PUT", "/api/books/10/review", body);
const ok = () => screen.getByRole("button", { name: /^(OK|Saving)/ });
const text = () => screen.getByRole("textbox", { name: /Your review/ });

beforeEach(() => localStorage.clear());

describe("rating a finished book", () => {
  it("names the local day the book was finished, not the UTC one", async () => {
    const item = rate(1, "Quiet Harbour");
    Object.assign(item.book, { finishedAt: "2026-12-18T23:30:00Z" }); // 00:30 on the 19th in Vienna
    setup([item]);
    expect(await screen.findByText(/You finished this book on 19 Dec/)).toBeInTheDocument();
  });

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
    expect(writes()).toEqual([put({ rating: 3.5, text: "Salt and fog.", spoilers: true, hardcoverText: "", hardcoverSpoilers: false })]);
    expect(screen.queryByTitle(/waiting for your decision/)).toBeNull();
    expect(localStorage).toHaveLength(0);
  });

  it("the review is optional", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")]);
    await user.click(await screen.findByRole("button", { name: "5 stars" }));
    await user.click(ok());
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    // Empty text and false are sent as they are: left out or null would not be the contract's "no review".
    expect(writes()).toEqual([put({ rating: 5, text: "", spoilers: false, hardcoverText: "", hardcoverSpoilers: false })]);
  });

  it("emptying the review sends empty text with the review it takes away", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")], { rating: 4, text: "Old words.", state: "sent", hardcoverText: "Old words." });
    await waitFor(() => expect(text()).toHaveValue("Old words."));
    await user.clear(text());
    await user.click(ok());
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    expect(writes()).toEqual([put({ rating: 4, text: "", spoilers: false, hardcoverText: "Old words.", hardcoverSpoilers: false })]);
  });

  it.each([
    ["marking", false],
    ["unmarking", true],
  ])("%s spoilers alone is a change that is sent, with stars and text as they were", async (_what, before) => {
    const { user } = setup([rate(1, "Quiet Harbour")], {
      rating: 4.5, text: "Same words.", spoilers: before, state: "sent", hardcoverText: "Same words.", hardcoverSpoilers: before,
    });
    await user.click(await screen.findByRole("checkbox", { name: "Contains spoilers" }));
    await user.click(ok());
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    expect(writes()).toEqual([put({ rating: 4.5, text: "Same words.", spoilers: !before, hardcoverText: "Same words.", hardcoverSpoilers: before })]);
  });

  it("a second click while saving sends nothing more", async () => {
    const answer = deferred<Response>();
    const { user } = setup([rate(1, "Quiet Harbour")], {}, { save: () => answer.promise });
    await user.click(await screen.findByRole("button", { name: "3 stars" }));
    await user.dblClick(ok());
    expect(ok()).toHaveTextContent("Saving…");
    await user.click(ok());
    answer.resolve(json(form({ state: "pending" })));
    await waitFor(() => expect(ok()).toHaveTextContent("OK"));
    expect(writes()).toEqual([put({ rating: 3, text: "", spoilers: false, hardcoverText: "", hardcoverSpoilers: false })]);
  });

  it("nothing can be changed while saving, so nothing typed then is lost with the saved draft (BS-45)", async () => {
    const answer = deferred<Response>();
    const { user } = setup([rate(1, "Quiet Harbour")], {}, { save: () => answer.promise });
    await user.click(await screen.findByRole("button", { name: "3 stars" }));
    await user.type(text(), "Lovely.");
    await user.click(ok());
    expect(text()).toHaveAttribute("readonly");
    await user.type(text(), " More");
    await user.click(screen.getByRole("button", { name: "4 stars" }));
    expect(text()).toHaveValue("Lovely.");
    expect(screen.getByRole("checkbox", { name: "Contains spoilers" })).toBeDisabled();
    expect(screen.getByRole("button", { name: /^Skip/ })).toBeDisabled();
    answer.resolve(json(form({ state: "pending" })));
    await waitFor(() => expect(ok()).toHaveTextContent("OK"));
    expect(writes()).toEqual([put({ rating: 3, text: "Lovely.", spoilers: false, hardcoverText: "", hardcoverSpoilers: false })]);
    expect(localStorage.getItem("bookserver.review-draft.10")).toBeNull();
  });

  // Pass-3 review, point 5: the draft goes with the request that saved or
  // skipped it, also when another decision follows at once or the page is
  // left before the answer; a draft changed meanwhile (another tab) stays.
  it("two quick Skips each drop their own draft, whatever order the answers come in", async () => {
    const answers = new Map<number, ReturnType<typeof deferred<void>>>([[1, deferred<void>()], [2, deferred<void>()]]);
    const { user } = setup([rate(1, "Quiet Harbour"), rate(2, "Paper Moons")], {}, { skip: (id) => answers.get(id)!.promise });
    await user.type(await screen.findByRole("textbox", { name: /Your review/ }), "First thought");
    await user.click(screen.getByRole("button", { name: /you are not asked again/ }));
    expect(await screen.findByRole("heading", { name: "Paper Moons" })).toBeInTheDocument();
    await user.type(text(), "Second thought");
    await user.click(screen.getByRole("button", { name: /you are not asked again/ }));
    await waitFor(() => expect(writes()).toHaveLength(2));
    answers.get(2)!.resolve();
    answers.get(1)!.resolve();
    await waitFor(() => expect(localStorage.getItem("bookserver.review-draft.10")).toBeNull());
    await waitFor(() => expect(localStorage.getItem("bookserver.review-draft.20")).toBeNull());
  });

  it("a saved draft goes even when the page was left before the answer", async () => {
    const answer = deferred<Response>();
    const { user, router } = setup([rate(1, "Quiet Harbour")], {}, { save: () => answer.promise });
    await user.click(await screen.findByRole("button", { name: "3 stars" }));
    await user.type(text(), "Lovely.");
    await user.click(ok());
    await waitFor(() => expect(writes()).toHaveLength(1));
    await router.navigate("/library");
    expect(await screen.findByTestId("elsewhere")).toBeInTheDocument();
    answer.resolve(json(form({ state: "pending" })));
    await waitFor(() => expect(localStorage.getItem("bookserver.review-draft.10")).toBeNull());
  });

  it("a draft changed elsewhere while saving is kept", async () => {
    const answer = deferred<Response>();
    const { user } = setup([rate(1, "Quiet Harbour")], {}, { save: () => answer.promise });
    await user.click(await screen.findByRole("button", { name: "3 stars" }));
    await user.type(text(), "Lovely.");
    await user.click(ok());
    await waitFor(() => expect(writes()).toHaveLength(1));
    // Another tab writes the same words again after this save started.
    const mine = JSON.parse(localStorage.getItem("bookserver.review-draft.10") ?? "null");
    localStorage.setItem("bookserver.review-draft.10", JSON.stringify({ ...mine, rev: "other-tab" }));
    answer.resolve(json(form({ state: "pending" })));
    await waitFor(() => expect(ok()).toHaveTextContent("OK"));
    expect(JSON.parse(localStorage.getItem("bookserver.review-draft.10") ?? "null")?.rev).toBe("other-tab");
  });

  it("a failed Skip keeps what was typed (BS-44)", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")], {}, { failSkip: true });
    await user.type(await screen.findByRole("textbox", { name: /Your review/ }), "Half a thought");
    await user.click(screen.getByRole("button", { name: /^Skip/ }));
    await waitFor(() => expect(writes()).toHaveLength(1));
    expect(await screen.findByRole("heading", { name: "Quiet Harbour" })).toBeInTheDocument();
    await waitFor(() => expect(text()).toHaveValue("Half a thought"));
    expect(JSON.parse(localStorage.getItem("bookserver.review-draft.10") ?? "null")?.text).toBe("Half a thought");
  });

  it("the nav badge asks for the counts only, never for the items (PERF-06)", async () => {
    setup([rate(1, "Quiet Harbour")]);
    await screen.findByRole("heading", { name: "Quiet Harbour" });
    await waitFor(() => expect(sent("GET", "/api/review/counts")).toHaveLength(1));
    // The one items request is the page's own, for the kinds it shows.
    expect(sent("GET", "/api/review").map((r) => r.query.get("kind"))).toEqual(["reading.rate,reading.reread,duplicate,hardcover.match,hardcover.gone,hardcover.conflict"]);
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

  it("Skip drops the question without a rating, and the draft once the server took it", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")]);
    await user.type(await screen.findByRole("textbox", { name: /Your review/ }), "x");
    await user.click(await screen.findByRole("button", { name: /^Skip/ }));
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    expect(writes()).toEqual([write("POST", "/api/review/1/resolve", { action: "skip" })]); // no choice, no seen
    await waitFor(() => expect(localStorage.getItem("bookserver.review-draft.10")).toBeNull());
  });

  it("keeps the form and says so when saving fails", async () => {
    const { user } = setup([rate(1, "Quiet Harbour")], {}, { failSave: true });
    await user.click(await screen.findByRole("button", { name: "2 stars" }));
    await user.type(text(), "Not lost.");
    await user.click(ok());
    expect(await screen.findByRole("alert")).toHaveTextContent("database is locked");
    expect(text()).toHaveValue("Not lost.");
    expect(ok()).toBeEnabled();
    const once = put({ rating: 2, text: "Not lost.", spoilers: false, hardcoverText: "", hardcoverSpoilers: false });
    expect(writes()).toEqual([once]); // not repeated by itself
    await user.click(ok());
    await waitFor(() => expect(writes()).toEqual([once, once]));
    await waitFor(() => expect(ok()).toBeEnabled());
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

  it.each([
    [true, "Marked as containing spoilers."],
    [false, "Not marked as containing spoilers."],
  ])("says which mark Hardcover has when only that changed (%s)", async (theirs, line) => {
    const { user } = setup([rate(1, "Quiet Harbour", "hardcoverChanged")], {
      rating: 4, text: "Same words.", spoilers: !theirs, state: "conflict", hardcoverText: "Same words.", hardcoverSpoilers: theirs,
    });
    expect(await screen.findByText(line)).toBeInTheDocument();
    await user.click(ok());
    await waitFor(() => expect(saved()).toHaveLength(1));
    expect(saved()[0].body).toMatchObject({ spoilers: !theirs, hardcoverSpoilers: theirs });
  });
});

// BS-02: a draft kept in the browser remembers the Hardcover review it was
// written against. If that review changed before the draft is saved, the
// form shows the one there now: it is never replaced unseen.
describe("a kept draft and a review changed on Hardcover", () => {
  const item = rate(1, "Quiet Harbour");
  let onHardcover: Partial<OwnReview>;

  /** Opens the form; the server answers with whatever Hardcover has now. */
  function visit() {
    serve((r) => {
      if (r.method === "GET" && r.path === "/api/review") return json({ items: [item], total: 1, byKind: { "reading.rate": 1 } });
      if (r.method === "GET" && r.path === "/api/books/10/review")
        return json(form({ rating: 4, state: "sent", text: "", ...onHardcover }));
      if (r.method === "PUT" && r.path === "/api/books/10/review") return json(form({ state: "pending" }));
      if (r.method === "GET" && r.path === "/api/books/10") return json(fullBook(item.book));
      return noAnswer(r);
    });
    return { ...renderAt(<ReviewPage />, { url: "/review", path: "/review" }), user: userEvent.setup() };
  }

  /** First visit: Hardcover has review A; a draft is typed, then Later. */
  async function draftAgainstA(spoilers = false) {
    onHardcover = { text: "Review A.", spoilers, hardcoverText: "Review A.", hardcoverSpoilers: spoilers };
    const first = visit();
    await waitFor(() => expect(text()).toHaveValue("Review A."));
    await first.user.clear(text());
    await first.user.type(text(), "Draft B.");
    await first.user.click(screen.getByRole("button", { name: "Later" }));
    first.unmount();
  }

  beforeEach(() => localStorage.clear());

  it("shows the review there now beside the draft, and sends back the one it showed", async () => {
    await draftAgainstA();
    onHardcover = { text: "Review C.", hardcoverText: "Review C." }; // written on the website meanwhile
    const { user } = visit();
    await waitFor(() => expect(text()).toHaveValue("Draft B."));
    expect(screen.getByText(/Hardcover's review changed/)).toBeInTheDocument();
    expect(screen.getByText("On Hardcover now")).toBeInTheDocument();
    expect(screen.getByText("Review C.")).toBeInTheDocument();
    expect(screen.getByText("Yours replaces the one on Hardcover.")).toBeInTheDocument();
    await user.click(ok());
    await waitFor(() => expect(saved()).toHaveLength(1));
    expect(saved()[0].body).toEqual({ rating: 4, text: "Draft B.", spoilers: false, hardcoverText: "Review C.", hardcoverSpoilers: false });
  });

  it("adds nothing when the review on Hardcover is still the one the draft was written against", async () => {
    await draftAgainstA();
    const { user } = visit();
    await waitFor(() => expect(text()).toHaveValue("Draft B."));
    expect(screen.queryByText("On Hardcover now")).toBeNull();
    expect(screen.getByText("How was it?")).toBeInTheDocument();
    await user.click(ok());
    await waitFor(() => expect(saved()).toHaveLength(1));
    expect(saved()[0].body).toMatchObject({ text: "Draft B.", hardcoverText: "Review A." });
  });

  it("shows it too when only the spoiler mark changed there", async () => {
    await draftAgainstA(false);
    onHardcover = { text: "Review A.", spoilers: true, hardcoverText: "Review A.", hardcoverSpoilers: true };
    const { user } = visit();
    await waitFor(() => expect(text()).toHaveValue("Draft B."));
    expect(screen.getByText("On Hardcover now")).toBeInTheDocument();
    expect(screen.getByText("Marked as containing spoilers.")).toBeInTheDocument();
    await user.click(ok());
    await waitFor(() => expect(saved()).toHaveLength(1));
    expect(saved()[0].body).toMatchObject({ text: "Draft B.", hardcoverText: "Review A.", hardcoverSpoilers: true });
  });

  it("Use this one takes Hardcover's review into the form instead of the draft", async () => {
    await draftAgainstA();
    onHardcover = { text: "Review C.", spoilers: true, hardcoverText: "Review C.", hardcoverSpoilers: true };
    const { user } = visit();
    await waitFor(() => expect(text()).toHaveValue("Draft B."));
    await user.click(screen.getByRole("button", { name: "Use this one" }));
    expect(text()).toHaveValue("Review C.");
    expect(screen.getByRole("checkbox", { name: "Contains spoilers" })).toBeChecked();
    expect(screen.queryByText("On Hardcover now")).toBeNull();
    await user.click(ok());
    await waitFor(() => expect(saved()).toHaveLength(1));
    expect(saved()[0].body).toEqual({ rating: 4, text: "Review C.", spoilers: true, hardcoverText: "Review C.", hardcoverSpoilers: true });
  });

  it("a draft kept before drafts remembered Hardcover's review shows the review there", async () => {
    localStorage.setItem("bookserver.review-draft.10", JSON.stringify({ rating: 3, text: "Old draft.", spoilers: false }));
    onHardcover = { text: "Review C.", hardcoverText: "Review C." };
    visit();
    await waitFor(() => expect(text()).toHaveValue("Old draft."));
    expect(screen.getByText("On Hardcover now")).toBeInTheDocument();
    expect(screen.getByText("Review C.")).toBeInTheDocument();
  });
});
