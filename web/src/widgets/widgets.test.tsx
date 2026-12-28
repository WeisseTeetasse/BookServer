// Representative home widgets in loading / empty / loaded / error states: they draw what the API computed and fit more books into wider sizes, never taller.
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ComponentType } from "react";
import { widgetDefs } from "./registry";
import type { WidgetOpts, WidgetProps } from "./types";
import { apiError, deferred, json, sent, serve } from "../test/http";
import { book, job, page } from "../test/data";
import { renderAt } from "../test/render";
import { useUploads } from "../state/uploads";
import type { CurrentRead, HardcoverGoal } from "../api/home";
import { FakeXHR } from "../test/xhr";

const SIZES = { small: { w: 4, h: 4, cols: 12 }, medium: { w: 8, h: 4, cols: 12 }, large: { w: 12, h: 4, cols: 12 } };

function show(type: string, { opts = {}, size = SIZES.medium, arranging = false }: { opts?: WidgetOpts; size?: WidgetProps["size"]; arranging?: boolean } = {}) {
  const def = widgetDefs[type];
  const C = def.Component as ComponentType<WidgetProps>;
  return renderAt(<C id="w1" opts={{ ...def.defaults, ...opts }} setOpts={() => {}} size={size} arranging={arranging} />);
}

const busy = () => document.querySelector('[aria-busy="true"]');

describe("Recently added", () => {
  it("shows a placeholder while loading, then the newest books as links to their pages", async () => {
    const held = deferred<Response>();
    serve({ "GET /api/books": () => held.promise });
    show("recent");
    expect(busy()).not.toBeNull();
    held.resolve(json(page([book({ id: 5, title: "Salt Road" }), book({ id: 4, title: "Paper Moons" })], 57)));
    expect(await screen.findByText("Salt Road")).toBeInTheDocument();
    expect(busy()).toBeNull();
    expect(screen.getByText("Salt Road").closest("a")).toHaveAttribute("href", "/books/5");
    expect(screen.getByRole("link", { name: /57 books/ })).toHaveAttribute("href", "/library");
    const q = sent("GET", "/api/books")[0].query;
    expect([q.get("sort"), q.get("order")]).toEqual(["added", "desc"]);
  });

  it("asks for and shows at most `max` books when that setting is set", async () => {
    serve({ "GET /api/books": (r) => json(page([1, 2, 3, 4, 5].map((id) => book({ id })).slice(0, Number(r.query.get("limit"))), 5)) });
    show("recent", { opts: { max: 2 } });
    await waitFor(() => expect(document.querySelectorAll(".strip-item")).toHaveLength(2));
    expect(sent("GET", "/api/books")[0].query.get("limit")).toBe("2");
  });

  it("says so when the library is empty", async () => {
    serve({ "GET /api/books": page([], 0) });
    show("recent");
    expect(await screen.findByText("No books yet")).toBeInTheDocument();
  });
});

describe("At a glance", () => {
  it("links each number to the books it counts", async () => {
    const totals: Record<string, number> = { reading: 2, want: 30, read: 12 };
    serve({ "GET /api/books": (r) => json(page([], totals[r.query.get("status") ?? ""] ?? 50)) });
    show("glance");
    const links = await screen.findAllByRole("link");
    await waitFor(() => expect(links.map((l) => l.textContent)).toEqual(["50books", "2reading", "30want to read", "12read"]));
    expect(links.map((l) => l.getAttribute("href"))).toEqual(
      ["/library", "/library?status=reading", "/library?status=want", "/library?status=read"]);
  });
});

describe("Now reading", () => {
  const read = (id: number, p: Partial<CurrentRead> = {}): CurrentRead => ({
    book: book({ id, title: `Book ${id}`, status: "reading", progress: 0.42 }),
    ...p,
  });

  it("shows each book's progress and what is left as the server reports it", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-12-17T12:00:00Z"));
    serve({ "GET /api/home/reading": { items: [read(1, { pagesLeft: 120, minutesLeft: 200, lastReadAt: "2026-12-16T18:00:00Z" })] } });
    show("nowreading");
    const card = (await screen.findByText("Book 1")).closest("a")!;
    expect(card).toHaveAttribute("href", "/books/1");
    expect(within(card).getByText("42%")).toBeInTheDocument();
    expect(within(card).getByLabelText("42 percent read")).toBeInTheDocument();
    expect(within(card).getByText("120 pages left · about 3 h 20 min")).toBeInTheDocument();
    expect(within(card).getByText("Last read yesterday")).toBeInTheDocument();
  });

  it("fits more books into a wider widget, never taller, and links to the rest", async () => {
    serve({ "GET /api/home/reading": { items: [1, 2, 3, 4, 5, 6, 7, 8, 9].map((id) => read(id)) } });
    const counts: number[] = [];
    for (const size of [SIZES.small, SIZES.medium, SIZES.large]) {
      const v = show("nowreading", { size });
      await screen.findByText("Book 1");
      const n = document.querySelectorAll(".nr-card").length;
      counts.push(n);
      expect(screen.getByRole("link", { name: new RegExp(`${9 - n} more`) })).toHaveAttribute("href", "/library?status=reading");
      v.unmount();
    }
    expect(counts[0]).toBeGreaterThan(0);
    expect(counts[1]).toBeGreaterThan(counts[0]);
    expect(counts[2]).toBeGreaterThan(counts[1]);
  });

  it("takes its links out of the tab order while the board is arranged", async () => {
    serve({ "GET /api/home/reading": { items: [read(1)] } });
    show("nowreading", { arranging: true });
    expect((await screen.findByText("Book 1")).closest("a")).toHaveAttribute("tabindex", "-1");
  });

  it("shows an empty state when nothing is being read", async () => {
    serve({ "GET /api/home/reading": { items: [] } });
    show("nowreading");
    expect(await screen.findByText("Nothing on the go")).toBeInTheDocument();
  });
});

describe("Review queue", () => {
  it("counts what waits by kind and leads to the review screen", async () => {
    serve({
      "GET /api/review": {
        items: [
          { id: 1, kind: "duplicate", book: book({ id: 1 }), actions: [], createdAt: "2026-12-17T10:00:00Z" },
          { id: 2, kind: "duplicate", book: book({ id: 2 }), actions: [], createdAt: "2026-12-17T10:00:00Z" },
          { id: 4, kind: "reading.rate", book: book({ id: 4 }), actions: ["skip"], createdAt: "2026-12-17T10:00:00Z" },
          { id: 3, kind: "hardcover.match", book: book({ id: 3 }), actions: [], createdAt: "2026-12-17T10:00:00Z" },
        ],
        total: 4,
        byKind: { duplicate: 2, "hardcover.match": 1, "hardcover.gone": 2, "reading.rate": 1 },
      },
    });
    show("review");
    expect(await screen.findByText("1 to rate · 2 possible duplicates · 3 to match on Hardcover")).toBeInTheDocument();
    expect(screen.getByText("6")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Start/ })).toHaveAttribute("href", "/review");
  });

  it("is all caught up with an empty queue", async () => {
    serve({ "GET /api/review": { items: [], total: 0, byKind: {} } });
    show("review");
    expect(await screen.findByText("All caught up")).toBeInTheDocument();
  });
});

describe("Reading goal", () => {
  const goal = (p: Partial<HardcoverGoal>): HardcoverGoal => ({
    id: 1,
    metric: "book",
    goal: 24,
    progress: 20,
    startDate: "2026-01-01",
    endDate: "2026-12-31",
    description: "",
    state: "active",
    archived: false,
    expected: 23,
    ahead: -3,
    daysLeft: 14,
    ...p,
  });

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-12-17T12:00:00Z"));
  });

  it("shows the current goal with the pace the server worked out", async () => {
    serve({
      "GET /api/hardcover/goals": {
        items: [
          goal({ id: 1, ahead: -3 }),
          goal({ id: 2, description: "Old goal", startDate: "2025-01-01", endDate: "2025-12-31" }),
          goal({ id: 3, description: "Archived goal", archived: true }),
        ],
      },
    });
    show("goals");
    expect(await screen.findByText("Read 24 books")).toBeInTheDocument();
    expect(screen.getByText("3 books behind")).toBeInTheDocument();
    expect(screen.getByText("20")).toBeInTheDocument();
    expect(screen.getByText("of 24")).toBeInTheDocument();
    expect(screen.getByText(/14 days left/)).toBeInTheDocument();
    expect(screen.queryByText("Old goal")).toBeNull();
    expect(screen.queryByText("Archived goal")).toBeNull();
  });

  it.each([
    [{ ahead: 2 }, "2 books ahead"],
    [{ ahead: 0.2 }, "On pace"],
    [{ progress: 24, ahead: 1 }, "Goal reached"],
    [{ metric: "page", goal: 5000, progress: 4000, ahead: -1 }, "1 page behind"],
  ])("reads the pace %o as %s", async (p, want) => {
    serve({ "GET /api/hardcover/goals": { items: [goal(p)] } });
    show("goals");
    expect(await screen.findByText(want)).toBeInTheDocument();
  });

  it("says when there is no goal right now, and when the server answers with an error", async () => {
    serve({ "GET /api/hardcover/goals": { items: [] } });
    const v = show("goals");
    expect(await screen.findByText("No goal right now")).toBeInTheDocument();
    v.unmount();
    serve({ "GET /api/hardcover/goals": () => apiError(503, "Hardcover is not connected") });
    show("goals");
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load this");
    expect(screen.queryByText("No goal right now")).toBeNull();
  });
});

describe("Uploads", () => {
  beforeEach(() => useUploads.setState({ uploads: [] }));

  it("shows uploads still sending, imports running, Kobo conversions and the last import", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-12-17T12:00:00Z"));
    useUploads.getState().put({ id: "u1", label: "Salt Road.epub", files: 1, loaded: 2_000_000, total: 4_000_000, state: "sending", startedAt: 1 });
    serve({
      "GET /api/jobs": {
        items: [
          job({ id: 40, kind: "kepubify", status: "running", progress: 0.5 }),
          job({ id: 39, kind: "kepubify", status: "queued", progress: 0 }),
          job({ id: 38, kind: "import", status: "running", progress: 0.25, title: "Importing 4 books", message: "1 of 4" }),
          job({ id: 30, kind: "demo", status: "running" }),
          job({
            id: 20,
            kind: "import",
            status: "done",
            progress: 1,
            finishedAt: "2026-12-17T08:00:00Z",
            result: { imported: [{}, { reviewItemId: 5 }], duplicates: [{}, {}, {}], failed: [] },
          }),
        ],
      },
    });
    show("uploads", { size: SIZES.large, opts: {} });
    expect(await screen.findByText("Sending Salt Road.epub")).toBeInTheDocument();
    expect(screen.getByText("50%")).toBeInTheDocument();
    expect(await screen.findByText("Importing 4 books")).toBeInTheDocument();
    expect(screen.getByText("1 of 4")).toBeInTheDocument();
    expect(screen.getByText("Converting 2 books for the Kobo")).toBeInTheDocument();
    expect(screen.getByText("2 added · 1 to review · 3 already in the library · today")).toBeInTheDocument();
    expect(screen.getByText("Working")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Add books/ })).toBeInTheDocument();
  });

  it("sends picked EPUB files (ignoring other files) and can stop them while they are sending", async () => {
    FakeXHR.all = [];
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    serve({ "GET /api/jobs": { items: [] } });
    show("uploads");
    const input = document.querySelector<HTMLInputElement>('input[type="file"]')!;
    const files = [new File(["x"], "Salt Road.epub"), new File(["y"], "notes.txt", { type: "text/plain" })];
    fireEvent.change(input, { target: { files } });
    await waitFor(() => expect(FakeXHR.all).toHaveLength(1));
    expect(FakeXHR.last.body!.getAll("files").map((f) => (f as File).name)).toEqual(["Salt Road.epub"]);
    expect(await screen.findByText("Sending Salt Road.epub")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Stop sending" }));
    expect(FakeXHR.last.aborted).toBe(true);
    await waitFor(() => expect(screen.queryByText("Sending Salt Road.epub")).toBeNull());
  });
});

describe("Library", () => {
  const routes = {
    "GET /api/books": () => json(page([book({ id: 1, title: "Salt Road" })], 1)),
    "GET /api/library/counts": { total: 1, status: { want: 1, reading: 0, read: 0, dnf: 0 } },
  };
  const query = () => Object.fromEntries(sent("GET", "/api/books").at(-1)?.query ?? []);

  it("shows the books in random order unless another sort was chosen", async () => {
    serve(routes);
    show("library", { opts: { status: "" } }); // as saved by someone who never chose a sort
    await waitFor(() => expect(query()).toMatchObject({ sort: "random", seed: expect.stringMatching(/^\d+$/) }));
    expect(screen.getByRole("combobox", { name: "Sort" })).toHaveDisplayValue("Random");
  });

  it.each([
    ["", "All"],
    ["reading", "Reading"],
  ])("marks only the chip of the chosen status (%j)", async (status, label) => {
    serve(routes);
    show("library", { opts: { status } });
    const chips = within(screen.getByRole("group", { name: "Reading status" }));
    expect(chips.getAllByRole("button").filter((b) => b.classList.contains("on")).map((b) => b.textContent)).toEqual([label]);
    await waitFor(() => expect(query().status ?? "").toBe(status));
  });

  it("keeps a sort chosen earlier", async () => {
    serve(routes);
    show("library", { opts: { sort: "added", status: "" } });
    await waitFor(() => expect(query()).toMatchObject({ sort: "added", order: "desc" }));
    expect(query()).not.toHaveProperty("seed");
  });
});

describe("Activity", () => {
  it("links All to the Activity page, not to Jobs", async () => {
    serve({ "GET /api/jobs": { items: [job({ id: 1, status: "done", title: "Import" })] } });
    show("activity");
    expect(await screen.findByRole("link", { name: /All/ })).toHaveAttribute("href", "/settings/activity");
  });
});

describe("Shelf", () => {
  it("shows the newest books of the chosen status, with a link to all of them", async () => {
    serve({ "GET /api/books": page([book({ id: 5, title: "Salt Road" })], 12) });
    show("shelf", { opts: { status: "want", shelfId: 0 } });
    expect((await screen.findByText("Salt Road")).closest("a")).toHaveAttribute("href", "/books/5");
    expect(screen.getByText("Want to read")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /12/ })).toHaveAttribute("href", "/library?status=want");
    expect(Object.fromEntries(sent("GET", "/api/books")[0].query)).toMatchObject({ status: "want", sort: "added", order: "desc" });
  });

  it("shows the books of one of your shelves in the shelf's own order", async () => {
    serve({
      "GET /api/shelves/3": { id: 3, name: "Beach", kind: "manual", sort: "shelf", order: "asc", bookCount: 1, readCount: 0, covers: [], createdAt: "2026-12-17T10:00:00Z", updatedAt: "2026-12-17T10:00:00Z" },
      "GET /api/books": page([book({ id: 6, title: "Paper Moons" })], 1),
    });
    show("shelf", { opts: { shelfId: 3 } });
    expect((await screen.findByText("Paper Moons")).closest("a")).toHaveAttribute("href", "/books/6");
    expect(await screen.findByText("Beach")).toBeInTheDocument();
    await waitFor(() => expect(Object.fromEntries(sent("GET", "/api/books").at(-1)!.query)).toMatchObject({ shelfId: "3", sort: "shelf", order: "asc" }));
  });
});

describe("Hardcover list", () => {
  const source = { key: "list:4", kind: "list" as const, name: "Summer", booksCount: 2, ranked: true, own: true, listId: 4 };

  it("shows the list's books in order: owned ones as links, the others only listed", async () => {
    serve({
      "GET /api/home/hardcover-lists": { items: [source], connected: true },
      "GET /api/home/hardcover-list": {
        source,
        total: 2,
        owned: 1,
        books: [
          { position: 1, hardcoverBookId: 11, title: "Salt Road", authors: ["Ada Example"], libraryBook: book({ id: 5, title: "Salt Road" }) },
          { position: 2, hardcoverBookId: 12, title: "Far Shore", authors: ["Bo Sample"] },
        ],
      },
    });
    show("hclist", { opts: { source: "list:4" } });
    expect((await screen.findByTitle("Salt Road")).getAttribute("href")).toBe("/books/5");
    expect(screen.getByTitle("Far Shore (not in your library)").closest("a")).toBeNull();
    // A ranked list shows each book's place on it.
    expect([...document.querySelectorAll(".strip-item")].map((e) => `${e.querySelector(".hl-n")?.textContent} ${e.querySelector(".strip-cap b")?.textContent}`)).toEqual([
      "1 Salt Road",
      "2 Far Shore",
    ]);
    expect(screen.getByText("Summer")).toBeInTheDocument();
    expect(screen.getByText("1 of 2 in library")).toBeInTheDocument();
    expect(screen.queryByText("This list is gone")).toBeNull();
    expect(sent("GET", "/api/home/hardcover-list")[0].query.get("source")).toBe("list:4");
  });

  it("says the list is gone only when the server says it does not have it", async () => {
    serve({
      "GET /api/home/hardcover-lists": { items: [], connected: true },
      "GET /api/home/hardcover-list": () => apiError(404, "list not found"),
    });
    show("hclist", { opts: { source: "list:4" } });
    expect(await screen.findByText("This list is gone")).toBeInTheDocument();
  });
});
