// The review page: one item at a time (duplicates, uncertain Hardcover
// matches, sync conflicts). Every decision sends the action the server offers
// for it, the next item appears at once, and the counts cover every kind the
// page shows.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ReviewPage } from "./ReviewPage";
import type { ReviewItem } from "../api/review";
import { apiError, deferred, json, noAnswer, sent, serve, write, writes, type Req } from "../test/http";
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
  return { ...renderAt(<ReviewPage />, { url: opts.url ?? "/review", path: "/review" }), user };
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
    ["Use the new file", "replaceOld"],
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
