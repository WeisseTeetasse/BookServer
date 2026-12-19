// The top-bar search (docs/architecture.md "Search"): ⌘K and / focus it; by-name results mixed with the UI's own pages ranked best first; `in:` / "quotes" / no name match search inside the books.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { SearchBox } from "./SearchBox";
import type { SearchGroup, SearchResult, TextSearchResult } from "../api/search";
import { apiError, deferred, json, sent, serve, type Req } from "../test/http";
import { book } from "../test/data";
import { renderAt } from "../test/render";

const bookHit = (id: number, title: string, score: number): SearchGroup["items"][number] => ({
  kind: "book",
  score,
  book: book({ id, title }),
  matched: "title",
});

function byName(groups: SearchGroup[]) {
  return (r: Req): Response => json({ query: r.query.get("q") ?? "", groups } satisfies SearchResult);
}

function inside(items: { id: number; title: string; passage: string }[]) {
  return (r: Req): Response =>
    json({
      query: r.query.get("q") ?? "",
      total: items.length,
      offset: 0,
      items: items.map((x) => ({
        book: book({ id: x.id, title: x.title }),
        chapters: 1,
        snippets: [{ page: 3, parts: [{ text: x.passage, hit: true }] }],
      })),
      index: { books: 3, indexed: 3, failed: 0, pages: 30, textBytes: 1000, sizeBytes: 100 },
    } satisfies TextSearchResult);
}

function setup(routes: Record<string, unknown>) {
  serve({ "GET /api/prefs/web.home.layout": () => apiError(404, "not found"), ...routes });
  const user = userEvent.setup();
  const view = renderAt(
    <>
      <input aria-label="Other field" />
      <SearchBox />
    </>,
    { url: "/" }, // mounted on every path, like the top bar
  );
  const field = () => screen.getByRole("combobox", { name: "Search everything" });
  return { ...view, user, field };
}

const qOf = (path: string) => sent("GET", path).map((r) => r.query.get("q"));

describe("focusing the field", () => {
  it("⌘K and Ctrl-K focus it from anywhere, even from another field", async () => {
    const { user, field } = setup({});
    expect(field()).not.toHaveFocus();
    await user.keyboard("{Meta>}k{/Meta}");
    expect(field()).toHaveFocus();
    await user.click(screen.getByLabelText("Other field"));
    await user.keyboard("{Control>}k{/Control}");
    expect(field()).toHaveFocus();
  });

  it("/ focuses it outside fields but types normally inside one", async () => {
    const { user, field } = setup({});
    await user.keyboard("/");
    expect(field()).toHaveFocus();
    expect(field()).toHaveValue("");
    await user.click(screen.getByLabelText("Other field"));
    await user.keyboard("/");
    expect(screen.getByLabelText("Other field")).toHaveFocus();
    expect(screen.getByLabelText("Other field")).toHaveValue("/");
  });

  it("Escape clears the text first, then closes", async () => {
    const { user, field } = setup({ "GET /api/search": byName([]), "GET /api/search/text": inside([]) });
    await user.click(field());
    await user.type(field(), "zebra");
    expect(field()).toHaveAttribute("aria-expanded", "true");
    await user.keyboard("{Escape}");
    expect(field()).toHaveValue("");
    expect(field()).toHaveAttribute("aria-expanded", "true");
    await user.keyboard("{Escape}");
    expect(field()).toHaveAttribute("aria-expanded", "false");
  });
});

describe("search by name", () => {
  it("asks the server, shows its groups and offers the search inside the books without running it", async () => {
    const { user, field } = setup({
      "GET /api/search": byName([{ kind: "book", total: 1, items: [bookHit(5, "Salt Road", 0.9)] }]),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "salt");
    expect(await screen.findByText("Salt Road")).toBeInTheDocument();
    expect(screen.getByText("Books")).toBeInTheDocument();
    expect(screen.getByText(/Search inside all books for “salt”/)).toBeInTheDocument();
    expect(qOf("/api/search")).toContain("salt");
    expect(sent("GET", "/api/search/text")).toHaveLength(0);
  });

  it("ranks the UI's own pages on the same scale: an exact page name comes before weaker server hits", async () => {
    const { user, field, router } = setup({
      "GET /api/search": byName([{ kind: "book", total: 1, items: [bookHit(9, "The Kobold Hoard", 0.8)] }]),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "kobo");
    const list = await screen.findByRole("listbox");
    await within(list).findByText("The Kobold Hoard");
    const heads = [...list.querySelectorAll(".sr-head > span:first-child")].map((e) => e.textContent);
    expect(heads.indexOf("Pages and commands")).toBeLessThan(heads.indexOf("Books"));
    // Enter takes the first (best) row: the Kobo settings page.
    await user.keyboard("{Enter}");
    expect(router.state.location.pathname).toBe("/settings/kobo");
  });

  it("opens a book from its row and closes", async () => {
    const { user, field, router } = setup({
      "GET /api/search": byName([{ kind: "book", total: 1, items: [bookHit(5, "Salt Road", 0.9)] }]),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "salt");
    await user.click(await screen.findByText("Salt Road"));
    expect(router.state.location.pathname).toBe("/books/5");
    expect(field()).toHaveValue("");
  });

  it("moves through the rows with the arrow keys", async () => {
    const { user, field, router } = setup({
      "GET /api/search": byName([
        { kind: "book", total: 2, items: [bookHit(5, "Salt Road", 0.95), bookHit(6, "Salt Marsh", 0.9)] },
      ]),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "zalt"); // matches no page of the UI
    await screen.findByText("Salt Marsh");
    await user.keyboard("{ArrowDown}{Enter}");
    expect(router.state.location.pathname).toBe("/books/6");
  });
});

describe("search inside the books", () => {
  it("goes straight inside the books for in:, without a search by name", async () => {
    const { user, field } = setup({
      "GET /api/search": byName([]),
      "GET /api/search/text": inside([{ id: 3, title: "Paper Moons", passage: "the grey sea" }]),
    });
    await user.type(field(), "in: grey sea");
    expect(await screen.findByText("Paper Moons")).toBeInTheDocument();
    expect(screen.getByText("the grey sea")).toBeInTheDocument();
    expect(screen.getByText("Inside the books")).toBeInTheDocument();
    expect(qOf("/api/search/text")).toContain("grey sea");
    expect(sent("GET", "/api/search")).toHaveLength(0);
  });

  it('sends "quoted words" as a phrase, quotes included', async () => {
    const { user, field } = setup({
      "GET /api/search": byName([]),
      "GET /api/search/text": inside([{ id: 3, title: "Paper Moons", passage: "grey sea" }]),
    });
    await user.type(field(), '"grey sea"');
    await screen.findByText("Paper Moons");
    expect(qOf("/api/search/text")).toContain('"grey sea"');
    expect(sent("GET", "/api/search")).toHaveLength(0);
  });

  it("searches inside the books by itself when nothing matches by name", async () => {
    const { user, field } = setup({
      "GET /api/search": byName([]),
      "GET /api/search/text": inside([{ id: 4, title: "Salt Road", passage: "zebra crossing" }]),
    });
    await user.type(field(), "zebra");
    expect(await screen.findByText("Nothing by that name. Inside the books")).toBeInTheDocument();
    expect(await screen.findByText("Salt Road")).toBeInTheDocument();
    expect(qOf("/api/search/text")).toContain("zebra");
  });

  it("runs the offered search inside the books on Enter", async () => {
    const { user, field } = setup({
      "GET /api/search": byName([{ kind: "book", total: 1, items: [bookHit(5, "Ship of Glass", 0.9)] }]),
      "GET /api/search/text": inside([{ id: 8, title: "Paper Moons", passage: "a ship" }]),
    });
    await user.type(field(), "ship");
    await screen.findByText("Ship of Glass");
    const offer = screen.getByText(/Search inside all books for “ship”/);
    await user.click(offer);
    expect(await screen.findByText("Paper Moons")).toBeInTheDocument();
    expect(qOf("/api/search/text")).toContain("ship");
  });

  it("opens a book found inside the books at the passage (?find=)", async () => {
    const { user, field, router } = setup({
      "GET /api/search": byName([]),
      "GET /api/search/text": inside([{ id: 3, title: "Paper Moons", passage: "grey sea" }]),
    });
    await user.type(field(), "in:grey sea");
    await user.click(await screen.findByText("Paper Moons"));
    await waitFor(() => expect(router.state.location.pathname).toBe("/books/3"));
    expect(new URLSearchParams(router.state.location.search).get("find")).toBe("grey sea");
  });
});

// BS-56: rows on screen may still be the previous text's while the next
// results load (80 ms debounce, then the request). Enter must never run one
// of them under the new text; it waits for the new rows and takes the best.
describe("Enter with results still on the way", () => {
  const zalt = byName([{ kind: "book", total: 2, items: [bookHit(5, "Salt Road", 0.95), bookHit(6, "Salt Marsh", 0.9)] }]);

  it("does not run the previous text's command when Enter comes before the debounce", async () => {
    const { user, field, router } = setup({
      "GET /api/search": (r: Req) => (r.query.get("q") === "kobo" ? byName([])(r) : zalt(r)),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "kobo");
    const list = await screen.findByRole("listbox");
    await within(list).findByText("Kobo");
    await waitFor(() => expect(qOf("/api/search")).toContain("kobo"));
    await user.clear(field());
    await user.type(field(), "zalt{Enter}"); // well inside the 80 ms
    expect(router.state.location.pathname).toBe("/");
    // The new rows arrive: the early Enter takes the best of them.
    await waitFor(() => expect(router.state.location.pathname).toBe("/books/5"));
  });

  it("waits for a slow answer and then opens the new text's best row, not the old highlighted one", async () => {
    const slow = deferred<Response>();
    const { user, field, router } = setup({
      "GET /api/search": (r: Req) =>
        r.query.get("q") === "salt"
          ? byName([{ kind: "book", total: 2, items: [bookHit(7, "Salt Fat", 0.95), bookHit(8, "Salt Sea", 0.9)] }])(r)
          : slow.promise,
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "salt");
    await screen.findByText("Salt Sea");
    await user.keyboard("{ArrowDown}"); // highlight "Salt Sea"
    await user.type(field(), "y");
    await waitFor(() => expect(qOf("/api/search")).toContain("salty"));
    await user.keyboard("{Enter}");
    await new Promise((r) => setTimeout(r, 30));
    expect(router.state.location.pathname).toBe("/"); // nothing ran under "salty"
    slow.resolve(zalt(sent("GET", "/api/search").at(-1)!));
    await waitFor(() => expect(router.state.location.pathname).toBe("/books/5"));
  });

  it("forgets an early Enter when the text changes again", async () => {
    const slow = deferred<Response>();
    const { user, field, router } = setup({
      "GET /api/search": (r: Req) => (r.query.get("q") === "zal" ? slow.promise : zalt(r)),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "zal");
    await waitFor(() => expect(qOf("/api/search")).toContain("zal"));
    await user.keyboard("{Enter}");
    await user.type(field(), "t");
    await screen.findByText("Salt Marsh");
    slow.resolve(json({ query: "zal", groups: [] }));
    await new Promise((r) => setTimeout(r, 30));
    expect(router.state.location.pathname).toBe("/");
    expect(field()).toHaveValue("zalt");
  });

  it("opens a passage with the text its result was found for", async () => {
    const slow = deferred<Response>();
    const { user, field, router } = setup({
      "GET /api/search": byName([]),
      "GET /api/search/text": (r: Req) =>
        r.query.get("q") === "grey" ? inside([{ id: 3, title: "Paper Moons", passage: "grey" }])(r) : slow.promise,
    });
    await user.type(field(), "in:grey");
    await screen.findByText("Paper Moons");
    await user.type(field(), " sea");
    await waitFor(() => expect(qOf("/api/search/text")).toContain("grey sea"));
    await user.click(screen.getByText("Paper Moons")); // still the result for "grey"
    await waitFor(() => expect(router.state.location.pathname).toBe("/books/3"));
    expect(new URLSearchParams(router.state.location.search).get("find")).toBe("grey");
  });
});

// BS-57: "N more" pages on (up to the server's 100 per kind) and then says
// honestly how many there are, instead of a button that does nothing.
describe("more of one kind", () => {
  const author = (id: number): SearchGroup["items"][number] => ({
    kind: "author",
    score: 0.9,
    author: { id, name: `Zed ${id}`, sortName: `${id}, Zed`, bookCount: 1, readCount: 0, covers: [] },
  });
  function authors(total: number) {
    return (r: Req): Response => {
      const limit = Number(r.query.get("limit") ?? 6);
      return byName([{ kind: "author", total, items: Array.from({ length: Math.min(limit, total) }, (_, i) => author(i + 1)) }])(r);
    };
  }

  it("each click shows more until all are there", async () => {
    const { user, field } = setup({ "GET /api/search": authors(70), "GET /api/search/text": inside([]) });
    await user.type(field(), "zed");
    await user.click(await screen.findByRole("button", { name: "64 more" }));
    await user.click(await screen.findByRole("button", { name: "14 more" }));
    await screen.findByText("Zed 70");
    expect(screen.queryByRole("button", { name: /more/ })).not.toBeInTheDocument();
    const limits = sent("GET", "/api/search").map((r) => r.query.get("limit"));
    expect(limits).toEqual([null, "56", "100"]);
    expect(sent("GET", "/api/search").every((r) => r.query.get("q") === "zed")).toBe(true);
  });

  it("stops at 100 and says how many there are", async () => {
    const { user, field } = setup({ "GET /api/search": authors(500), "GET /api/search/text": inside([]) });
    await user.type(field(), "zed");
    await user.click(await screen.findByRole("button", { name: "More" }));
    await user.click(await screen.findByRole("button", { name: "More" }));
    expect(await screen.findByText("The first 100 of 500+. Type more to narrow it down.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "More" })).not.toBeInTheDocument();
  });

  it("books lead to the library with the same text", async () => {
    const { user, field, router } = setup({
      "GET /api/search": byName([{ kind: "book", total: 40, items: [bookHit(5, "Salt Road", 0.9)] }]),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "zalt");
    await user.click(await screen.findByRole("button", { name: /All 40 books in the library/ }));
    expect(router.state.location.pathname).toBe("/library");
    expect(new URLSearchParams(router.state.location.search).get("q")).toBe("zalt");
  });
});

// The results panel is wider than the field. Near the right edge it shifts
// left so it ends at the top bar's padding (commit a194c40: it ran past the
// window in Safari at 1440 px). jsdom has no layout, so the sizes are given.
describe("results panel placement", () => {
  function layout({ fieldLeft, panelWidth, windowWidth }: { fieldLeft: number; panelWidth: number; windowWidth: number }) {
    vi.spyOn(document.documentElement, "clientWidth", "get").mockImplementation(() => windowWidth);
    const rect = HTMLElement.prototype.getBoundingClientRect;
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      return this.classList.contains("sbox") ? DOMRect.fromRect({ x: fieldLeft, y: 10, width: 320, height: 40 }) : rect.call(this);
    });
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (this: HTMLElement) {
      return this.classList.contains("sbox-panel") ? panelWidth : 0;
    });
  }

  function open() {
    serve({ "GET /api/prefs/web.home.layout": () => apiError(404, "not found") });
    const user = userEvent.setup();
    renderAt(
      <div className="topbar" style={{ paddingRight: "24px" }}>
        <SearchBox />
      </div>,
      { url: "/" },
    );
    return { user, field: () => screen.getByRole("combobox", { name: "Search everything" }) };
  }

  it("shifts left just enough to end at the top bar's padding", async () => {
    layout({ fieldLeft: 1100, panelWidth: 560, windowWidth: 1440 });
    const { user, field } = open();
    await user.click(field());
    // 1100 + 560 = 1660 must end at 1440 - 24 = 1416: 244 px to the left.
    expect(screen.getByRole("listbox")).toHaveStyle({ left: "-244px" });
  });

  it("stays put where it fits", async () => {
    layout({ fieldLeft: 400, panelWidth: 560, windowWidth: 1440 });
    const { user, field } = open();
    await user.click(field());
    expect(screen.getByRole("listbox").style.left).toBe("");
  });

  it("is placed again when the window is resized", async () => {
    let width = 1440;
    layout({ fieldLeft: 1100, panelWidth: 560, windowWidth: 0 });
    vi.spyOn(document.documentElement, "clientWidth", "get").mockImplementation(() => width);
    const { user, field } = open();
    await user.click(field());
    expect(screen.getByRole("listbox")).toHaveStyle({ left: "-244px" });
    width = 1800;
    window.dispatchEvent(new Event("resize"));
    expect(screen.getByRole("listbox").style.left).toBe("");
  });
});
