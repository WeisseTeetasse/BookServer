// The review page: one item at a time (duplicates, uncertain Hardcover
// matches, sync conflicts). Every decision sends the action the server offers
// for it, the next item appears at once, and the counts cover every kind the
// page shows.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ReviewPage } from "./ReviewPage";
import { Failures } from "../components/Failures";
import type { ReviewItem } from "../api/review";
import { apiError, deferred, fetchMock, json, noAnswer, sent, serve, write, writes, type Req } from "../test/http";
import { book, fullBook } from "../test/data";
import { renderAt } from "../test/render";

const dup = (id: number, title: string, other: string): ReviewItem => ({
  id,
  kind: "duplicate",
  book: book({ id: id * 10, title }),
  otherBook: book({ id: id * 10 + 1, title: other }),
  reason: "sameIsbn",
  actions: ["keepOld", "replaceOld", "keepBoth"],
  createdAt: "2026-12-17T10:00:00Z",
});

const conflict = (id: number, title: string): ReviewItem => ({
  id,
  kind: "hardcover.conflict",
  book: book({ id: id * 10, title }),
  actions: ["keepLibrary", "keepHardcover"],
  createdAt: "2026-12-17T10:00:00Z",
});

const match = (id: number, title: string): ReviewItem => ({
  id,
  kind: "hardcover.match",
  book: book({ id: id * 10, title }),
  reason: "uncertain",
  actions: ["link", "noMatch"],
  createdAt: "2026-12-17T10:00:00Z",
});

const reread = (id: number, title: string): ReviewItem => ({
  id,
  kind: "reading.reread",
  book: book({ id: id * 10, title, status: "read", rating: 4.5 }),
  look: { day: "2026-12-11", minutes: 42 },
  actions: ["reread", "justLooking"],
  createdAt: "2026-12-17T10:00:00Z",
});

function queue(items: ReviewItem[]) {
  const byKind: Record<string, number> = {};
  for (const i of items) byKind[i.kind] = (byKind[i.kind] ?? 0) + 1;
  return { items, total: items.length, byKind };
}

const CONFLICTS = [
  { bookId: 50, title: "Quiet Harbour", field: "rating", libraryValue: "4", hardcoverValue: "3.5", detectedAt: "2026-12-17T10:00:00Z" },
  { bookId: 60, title: "Other Book", field: "status", libraryValue: "read", hardcoverValue: "", detectedAt: "2026-12-17T10:00:00Z" },
];

function setup(
  items: ReviewItem[] | "error",
  opts: { resolve?: (r: Req) => Response | Promise<Response>; url?: string; conflicts?: () => typeof CONFLICTS } = {},
) {
  // Like the server, a resolved item leaves the queue for good.
  const done = new Set<number>();
  serve((r) => {
    let m: RegExpMatchArray | null;
    if (r.method === "GET" && r.path === "/api/review") {
      if (items === "error") return apiError(500, "database is locked");
      // Like the server: the asked kinds, oldest first, up to the limit; counts of the whole queue.
      const left = items.filter((i) => !done.has(i.id));
      const kinds = r.query.get("kind")?.split(",");
      const page = queue(left);
      const picked = left.filter((i) => !kinds || kinds.includes(i.kind)).slice(0, Number(r.query.get("limit") ?? 100));
      return json({ ...page, items: picked });
    }
    if (r.method === "POST" && (m = r.path.match(/^\/api\/review\/(\d+)\/resolve$/))) {
      if (opts.resolve) return opts.resolve(r);
      done.add(Number(m[1]));
      return json({ id: Number(m[1]) });
    }
    if (r.method === "GET" && (m = r.path.match(/^\/api\/books\/(\d+)$/))) {
      const id = Number(m[1]);
      const all = items === "error" ? [] : items.flatMap((i) => [i.book, i.otherBook]);
      const b = all.find((x) => x?.id === id);
      return b ? json(fullBook(b)) : apiError(404, "book not found");
    }
    if (r.method === "GET" && r.path === "/api/hardcover/sync/conflicts")
      return json({ items: opts.conflicts?.() ?? CONFLICTS });
    if (r.method === "GET" && (m = r.path.match(/^\/api\/hardcover\/matches\/(\d+)$/)))
      return json({ bookId: Number(m[1]), state: "review", score: 0.3, method: "search", candidates: [], updatedAt: "2026-12-17T10:00:00Z" });
    return noAnswer(r);
  });
  const user = userEvent.setup();
  return { ...renderAt(<><ReviewPage /><Failures /></>, { url: opts.url ?? "/review", path: "/review" }), user };
}

const resolved = () => sent("POST", /^\/api\/review\/\d+\/resolve$/);
const tab = (name: RegExp) => within(screen.getByRole("navigation", { name: "Show" })).getByRole("button", { name });

describe("review page counts", () => {
  // BUG (fixed with this test): "All" left sync conflicts out, so a queue
  // holding only a conflict said "nothing waiting" while showing it.
  it("counts sync conflicts in the total and on All", async () => {
    setup([conflict(5, "Quiet Harbour")]);
    expect(await screen.findByText("1 waiting")).toBeInTheDocument();
    expect(screen.queryByText("nothing waiting")).toBeNull();
    expect(tab(/^All/)).toHaveTextContent("1");
    expect(tab(/^Sync conflicts/)).toHaveTextContent("1");
  });

  it("adds up every kind on All", async () => {
    setup([dup(1, "A", "A old"), match(2, "B"), conflict(5, "Quiet Harbour")]);
    expect(await screen.findByText("3 waiting")).toBeInTheDocument();
    expect(tab(/^All/)).toHaveTextContent("3");
    expect(tab(/^Duplicates/)).toHaveTextContent("1");
    expect(tab(/^Hardcover/)).toHaveTextContent("1");
  });

  it("says nothing is waiting for an empty queue", async () => {
    setup([]);
    expect(await screen.findByText("nothing waiting")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "All caught up" })).toBeInTheDocument();
  });

  it("says so when the queue cannot be loaded", async () => {
    setup("error");
    expect(await screen.findByText("The review queue could not be loaded")).toBeInTheDocument();
  });

  it("shows only the chosen kind", async () => {
    const { user } = setup([dup(1, "Dup Book", "Dup Old"), conflict(5, "Quiet Harbour")]);
    await screen.findByText("Is this the same book?");
    await user.click(tab(/^Sync conflicts/));
    expect(await screen.findByRole("link", { name: "Quiet Harbour" })).toBeInTheDocument();
    expect(screen.queryByText("Is this the same book?")).toBeNull();
  });

  it("finds a kind that waits behind more than one page of another kind (BS-37)", async () => {
    const dups = Array.from({ length: 501 }, (_, k) => dup(k + 1, `Dup ${k + 1}`, `Old ${k + 1}`));
    const { user } = setup([...dups, conflict(900, "Quiet Harbour")]);
    await screen.findByText("Is this the same book?");
    await user.click(tab(/^Sync conflicts/));
    expect(await screen.findByRole("link", { name: "Quiet Harbour" })).toBeInTheDocument();
    expect(tab(/^Sync conflicts/)).toHaveTextContent("1");
    expect(sent("GET", "/api/review").at(-1)?.query.get("kind")).toBe("hardcover.conflict");
  });
});

describe("review decisions", () => {
  it.each([
    ["Keep the one I had", "keepOld"],
    ["Keep the new edition", "replaceOld"],
    ["Keep both", "keepBoth"],
  ])("duplicate: %s sends %s for that item", async (label, action) => {
    const { user } = setup([dup(1, "Lighthouse", "Lighthouse (old)")]);
    await screen.findByText("Is this the same book?");
    await user.click(screen.getByRole("button", { name: new RegExp(label) }));
    await waitFor(() => expect(resolved()).toHaveLength(1));
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    expect(writes()).toEqual([write("POST", "/api/review/1/resolve", { action })]); // no choice, no seen
  });

  it("shows the next item at once, before the server answers", async () => {
    const answer = deferred<Response>();
    const { user } = setup([dup(1, "First Book", "First (old)"), dup(2, "Second Book", "Second (old)")], {
      resolve: () => answer.promise,
    });
    expect(await screen.findByRole("heading", { name: "First Book" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Keep both/ }));
    expect(await screen.findByRole("heading", { name: "Second Book" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "First Book" })).toBeNull();
    answer.resolve(json({ id: 1 }));
  });

  it("sync conflict: Keep library and Keep Hardcover send their actions", async () => {
    const { user } = setup([conflict(5, "Quiet Harbour"), conflict(6, "Other Book")]);
    await screen.findByRole("link", { name: "Quiet Harbour" });
    // The conflicting values are shown.
    expect(await screen.findByText("4 ★")).toBeInTheDocument();
    expect(screen.getByText("3.5 ★")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep library" }));
    await waitFor(() => expect(resolved()).toHaveLength(1));
    await screen.findByRole("link", { name: "Other Book" });
    await user.click(screen.getByRole("button", { name: "Keep Hardcover" }));
    await waitFor(() => expect(resolved()).toHaveLength(2));
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    // One request each; an empty value is sent as "", and choice is left out (null would mean "none of them").
    expect(writes()).toEqual([
      write("POST", "/api/review/5/resolve", { action: "keepLibrary", seen: [{ field: "rating", libraryValue: "4", hardcoverValue: "3.5" }] }),
      write("POST", "/api/review/6/resolve", { action: "keepHardcover", seen: [{ field: "status", libraryValue: "read", hardcoverValue: "" }] }),
    ]);
  });

  it("sync conflict: every conflicting field of the book is sent as seen, other books' are not", async () => {
    const { user } = setup([conflict(5, "Quiet Harbour")], {
      conflicts: () => [...CONFLICTS, { ...CONFLICTS[0], field: "status", libraryValue: "", hardcoverValue: "dnf" }],
    });
    expect(await screen.findByText("4 ★")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep library" }));
    expect(await screen.findByRole("heading", { name: "All caught up" })).toBeInTheDocument();
    expect(writes()).toEqual([
      write("POST", "/api/review/5/resolve", {
        action: "keepLibrary",
        seen: [
          { field: "rating", libraryValue: "4", hardcoverValue: "3.5" },
          { field: "status", libraryValue: "", hardcoverValue: "dnf" },
        ],
      }),
    ]);
  });

  it("sync conflict: nothing can be decided before its values are on screen", async () => {
    setup([conflict(5, "Quiet Harbour")], { conflicts: () => [] });
    await screen.findByRole("link", { name: "Quiet Harbour" });
    expect(screen.getByRole("button", { name: "Keep library" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Keep Hardcover" })).toBeDisabled();
  });

  // BS-09: Hardcover went from 3.5 to 5 stars while the page showed 3.5.
  it("sync conflict: a decision on old values comes back with the current ones and says so", async () => {
    let hardcoverValue = "3.5";
    const { user } = setup([dup(1, "First Book", "First (old)"), conflict(5, "Quiet Harbour")], {
      conflicts: () => [{ ...CONFLICTS[0], hardcoverValue }],
      resolve: (r) =>
        (r.body as { seen: { hardcoverValue: string }[] }).seen[0].hardcoverValue === hardcoverValue
          ? json({ itemId: 5 })
          : apiError(409, "the values changed since they were shown; look at them again"),
    });
    await screen.findByRole("heading", { name: "First Book" });
    await user.click(screen.getByRole("button", { name: "Decide later" }));
    expect(await screen.findByText("3.5 ★")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();

    hardcoverValue = "5";
    await user.click(screen.getByRole("button", { name: "Keep Hardcover" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("nothing was done");
    expect(await screen.findByText("5 ★")).toBeInTheDocument();
    expect(screen.queryByText("3.5 ★")).toBeNull();
    expect(screen.getByRole("link", { name: "Quiet Harbour" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Keep Hardcover" }));
    await waitFor(() => expect(resolved()).toHaveLength(2));
    expect(writes()).toEqual(
      ["3.5", "5"].map((hardcoverValue) =>
        write("POST", "/api/review/5/resolve", { action: "keepHardcover", seen: [{ field: "rating", libraryValue: "4", hardcoverValue }] }),
      ),
    );
  });

  it("Decide later and the arrow keys move on without deciding", async () => {
    const { user } = setup([dup(1, "First Book", "First (old)"), dup(2, "Second Book", "Second (old)")]);
    await screen.findByRole("heading", { name: "First Book" });
    expect(screen.getByText("1 of 2")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Decide later" }));
    expect(await screen.findByRole("heading", { name: "Second Book" })).toBeInTheDocument();
    await user.keyboard("{ArrowRight}");
    expect(await screen.findByRole("heading", { name: "First Book" })).toBeInTheDocument();
    await user.keyboard("{ArrowLeft}");
    expect(await screen.findByRole("heading", { name: "Second Book" })).toBeInTheDocument();
    expect(writes()).toEqual([]);
  });

  it("an upload whose look-alike is gone can only be kept", async () => {
    const item = { ...dup(1, "Lonely Book", "x"), otherBook: undefined };
    const { user } = setup([item]);
    await user.click(await screen.findByRole("button", { name: "Keep it" }));
    await waitFor(() => expect(resolved()[0]?.body).toMatchObject({ action: "keepBoth" }));
  });
});

// Pass 4, finding 13: an ordinary failure was swallowed, and the item came
// back without a word.
describe("a review decision that fails", () => {
  const three = () => [dup(1, "First Book", "x1"), dup(2, "Second Book", "x2"), dup(3, "Third Book", "x3")];
  const heading = (name: string) => screen.findByRole("heading", { name });
  const keepBoth = () => screen.getByRole("button", { name: /Keep both/ });

  it.each([
    ["a server error", () => apiError(500, "database is locked"), "database is locked"],
    ["no answer", () => Promise.reject(new TypeError("Load failed")), "the server did not answer"],
  ])("%s: names the book, keeps the next one on screen, and explains when it is back", async (_what, fail, text) => {
    const { user } = setup(three(), { resolve: fail });
    await heading("First Book");
    await user.click(keepBoth());
    await heading("Second Book");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Your decision on “First Book” was not saved");
    expect(alert).toHaveTextContent(new RegExp(text, "i"));
    expect(await screen.findByText("2 of 3")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Second Book" })).toBeInTheDocument();
    await user.click(screen.getByTitle(/^Previous/));
    await heading("First Book");
    expect(screen.getByRole("status")).toHaveTextContent(`Your last decision on this book was not saved: ${text}. Please decide again.`);
  });

  it("comes back even when the queue cannot be loaded again", async () => {
    const { user } = setup(three(), { resolve: () => Promise.reject(new TypeError("Load failed")) });
    await heading("First Book");
    const answer = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((i, init) => ((i as Request).method === "GET" ? Promise.reject(new TypeError("Load failed")) : answer(i, init)));
    await user.click(keepBoth());
    expect(await screen.findByText("2 of 3")).toBeInTheDocument();
    expect(screen.getByText("3 waiting")).toBeInTheDocument();
  });

  it("two decisions answered in the other order: only the failed one comes back, under its own name", async () => {
    const answers = { 1: deferred<Response>(), 2: deferred<Response>() };
    const items = three();
    const { user } = setup(items, {
      resolve: (r) => answers[Number(r.path.match(/(\d+)\/resolve/)![1]) as 1 | 2].promise,
    });
    await heading("First Book");
    await user.click(keepBoth());
    await heading("Second Book");
    await user.click(keepBoth());
    await heading("Third Book");
    // The second is refused first; the first is still on its way and stays away through the refetch.
    const before = sent("GET", "/api/review").length;
    answers[2].resolve(apiError(500, "database is locked"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Your decision on “Second Book” was not saved");
    await waitFor(() => expect(sent("GET", "/api/review").length).toBeGreaterThan(before));
    expect(await screen.findByText("2 of 2")).toBeInTheDocument();
    expect(screen.getByText("2 waiting")).toBeInTheDocument();
    items.shift(); // the server took the first
    answers[1].resolve(json({ id: 1 }));
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.getByText("2 of 2")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Third Book" })).toBeInTheDocument();
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(resolved()).toHaveLength(2);
  });

  it("Try again sends the same decision once more, and the message goes", async () => {
    let n = 0;
    const items = three();
    const { user } = setup(items, {
      resolve: () => {
        if (++n === 1) return apiError(500, "database is locked");
        items.shift();
        return json({ id: 1 });
      },
    });
    await heading("First Book");
    await user.click(keepBoth());
    await user.click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByText("1 of 2")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(resolved().map((r) => [r.path, r.body])).toEqual([1, 2].map(() => ["/api/review/1/resolve", { action: "keepBoth" }]));
  });

  it("a decision on old values is told by the item only, not twice", async () => {
    const { user } = setup([conflict(5, "Quiet Harbour")], { resolve: () => apiError(409, "the values changed") });
    await screen.findByText("4 ★");
    await user.click(screen.getByRole("button", { name: "Keep library" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("nothing was done");
    expect(screen.getAllByRole("alert")).toHaveLength(1);
  });
});

it("warns before discarding annotations and lets the reader skip the pair", async () => {
  const { user } = setup([{ ...dup(1, "First", "Older"), reason: "sameHardcoverBook",
    edition: { highlights: 3, reading: true, shelves: 2, linked: true } }, dup(2, "Second", "Other")]);
  await screen.findByText(/Both link to the same Hardcover book/);
  expect(screen.getByText(/permanently deletes/)).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Decide later" }));
  expect(resolved()).toEqual([]);
});

describe("what merging two editions can cost", () => {
  const none = { highlights: 0, reading: false, shelves: 0, linked: false };
  const moves = /Changing files can move Kobo positions and highlight anchors/;
  const unlinks = /Deleting the last link also removes the Hardcover entry/;

  it.each([
    ["nothing to lose", {}, {}, false, false],
    ["the kept copy has highlights", {}, { highlights: 2 }, true, false],
    ["the kept copy is being read", {}, { reading: true }, true, false],
    ["the new copy is being read", { reading: true }, {}, true, false],
    ["the new copy is linked to Hardcover", { linked: true }, {}, false, true],
  ])("%s", async (_, edition, otherEdition, warnsMove, warnsLink) => {
    setup([{ ...dup(1, "New", "Old"), edition: { ...none, ...edition }, otherEdition: { ...none, ...otherEdition } }]);
    await screen.findByText("Is this the same book?");
    expect(screen.queryByText(moves) !== null).toBe(warnsMove);
    expect(screen.queryByText(unlinks) !== null).toBe(warnsLink);
    expect(screen.queryByText(/permanently deletes/)).toBeNull();
  });
});

describe("a read book opened again on the Kobo", () => {
  it("asks whether it is a reread, with what was seen on the Kobo", async () => {
    setup([reread(7, "Old Friend")]);
    expect(await screen.findByText("Are you rereading this?")).toBeInTheDocument();
    expect(screen.getByText(/open on the Kobo for 42 min since 11 Dec/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Old Friend" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^No, just looking/ })).toHaveTextContent("It stays Read, and nothing is counted.");
    expect(tab(/^Rereads/)).toHaveTextContent("1");
    expect(tab(/^All/)).toHaveTextContent("1");
    expect(screen.queryByRole("button", { name: "Decide later" })).toBeNull(); // nothing else waits
  });

  it.each([
    [/^Yes, reading it again/, "reread"],
    [/^No, just looking/, "justLooking"],
  ])("%s sends %s and shows the next book", async (name, action) => {
    const { user } = setup([reread(7, "Old Friend"), dup(1, "Dup Book", "Dup Old")]);
    await user.click(await screen.findByRole("button", { name }));
    expect(await screen.findByText("Is this the same book?")).toBeInTheDocument();
    await waitFor(() => expect(writes()).toEqual([write("POST", "/api/review/7/resolve", { action })]));
  });

  it("can wait", async () => {
    const { user } = setup([reread(7, "Old Friend"), dup(1, "Dup Book", "Dup Old")]);
    await screen.findByText("Are you rereading this?");
    await user.click(screen.getByRole("button", { name: "Decide later" }));
    expect(await screen.findByText("Is this the same book?")).toBeInTheDocument();
    expect(writes()).toEqual([]);
  });
});
