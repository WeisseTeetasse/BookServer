// The top-bar search (docs/architecture.md "Search"): ⌘K and / focus it; by-name results mixed with the UI's own pages ranked best first; `in:` / "quotes" / no name match search inside the books.
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { SearchBox } from "./SearchBox";
import { Failures } from "../components/Failures";
import { useSaveSyncSettings, type SyncSettings } from "../api/hcsync";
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
      <Failures />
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
    // Slow typing may search for the first words too; the whole text follows.
    await waitFor(() => expect(qOf("/api/search/text")).toContain("grey sea"));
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

describe("passages open the reader", () => {
  /** One book with two passages the reader can open. */
  const places = (r: Req): Response =>
    json({
      query: r.query.get("q") ?? "",
      total: 1,
      offset: 0,
      items: [
        {
          book: book({ id: 3, title: "Paper Moons" }),
          chapters: 2,
          snippets: [
            { page: 3, file: "OEBPS/c3.xhtml", match: 1, parts: [{ text: "first passage", hit: true }] },
            { page: 5, file: "OEBPS/c5.xhtml", match: 0, parts: [{ text: "second passage", hit: true }] },
          ],
        },
      ],
      index: { books: 3, indexed: 3, failed: 0, pages: 30, textBytes: 1000, sizeBytes: 100 },
    } satisfies TextSearchResult);
  const first = "/read/3?q=grey+sea&file=OEBPS%2Fc3.xhtml&match=1";
  const second = "/read/3?q=grey+sea&file=OEBPS%2Fc5.xhtml&match=0";

  async function search() {
    const view = setup({ "GET /api/search": byName([]), "GET /api/search/text": places });
    await view.user.type(view.field(), "in:grey sea");
    await screen.findByText("first passage");
    await waitFor(() => expect(qOf("/api/search/text")).toContain("grey sea"));
    await waitFor(() => expect(screen.getByText("first passage").closest("a")).toHaveAttribute("href", first));
    return view;
  }
  const windows = () => vi.spyOn(window, "open").mockReturnValue({ opener: window } as unknown as Window);

  it("links each passage to the reader at that hit, in a window of its own", async () => {
    const { user, router } = await search();
    const link = screen.getByText("second passage").closest("a")!;
    expect(link).toHaveAttribute("href", second);
    expect(link).toHaveAttribute("target", "_blank");
    await user.click(screen.getByText("second passage"));
    // The app stays where it is, and the hits stay up for the next one.
    expect(router.state.location.pathname).toBe("/");
    expect(screen.getByText("first passage")).toBeInTheDocument();
  });

  it("opens the first passage on Enter", async () => {
    const open = windows();
    const { user, router } = await search();
    await user.keyboard("{Enter}");
    expect(open.mock.calls).toEqual([[first, "_blank"]]);
    expect((open.mock.results[0].value as Window).opener).toBeNull();
    expect(router.state.location.pathname).toBe("/");
    open.mockRestore();
  });

  it("takes this window when the browser allows no new one", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const { user, router } = await search();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(router.state.location.pathname).toBe("/read/3"));
    expect(router.state.location.search).toBe("?q=grey+sea&file=OEBPS%2Fc3.xhtml&match=1");
    open.mockRestore();
  });

  it("still opens the book page from the title", async () => {
    const open = windows();
    const { user, router } = await search();
    await user.click(screen.getByText("Paper Moons"));
    await waitFor(() => expect(router.state.location.pathname).toBe("/books/3"));
    expect(new URLSearchParams(router.state.location.search).get("find")).toBe("grey sea");
    expect(open).not.toHaveBeenCalled();
    open.mockRestore();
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

// Pass 4, F10: a panel that was closed, however, takes its waiting Enter with
// it; a late answer opens nothing, also when the same text is open again.
describe("a waiting Enter ends with the panel", () => {
  async function early(query = "zalt") {
    const slow = deferred<Response>();
    const s = setup({ "GET /api/search": () => slow.promise, "GET /api/search/text": inside([]) });
    await s.user.type(s.field(), query);
    await waitFor(() => expect(qOf("/api/search")).toContain(query));
    await s.user.keyboard("{Enter}");
    const release = async () => {
      slow.resolve(json({ query, groups: [{ kind: "book", total: 1, items: [bookHit(5, "Salt Road", 0.95)] }] }));
      await act(() => new Promise((r) => setTimeout(r, 30)));
    };
    return { ...s, release };
  }

  it("runs when nothing was closed (the same setup, as a check)", async () => {
    const { release, router } = await early();
    await release();
    expect(router.state.location.pathname).toBe("/books/5");
  });

  it("click outside", async () => {
    const { user, release, router } = await early();
    await user.click(screen.getByLabelText("Other field"));
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    await release();
    expect(router.state.location.pathname).toBe("/");
  });

  it("another page", async () => {
    const { release, router } = await early();
    await act(() => router.navigate("/highlights"));
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    await release();
    expect(router.state.location.pathname).toBe("/highlights");
  });

  it("another page in the same moment as the answer", async () => {
    const { qc, release, router } = await early();
    await act(async () => {
      void router.navigate("/highlights");
      qc.setQueryData(["books", "search", "zalt", "", 0], { query: "zalt", groups: [{ kind: "book", total: 1, items: [bookHit(5, "Salt Road", 0.95)] }] });
    });
    await release();
    expect(router.state.location.pathname).toBe("/highlights");
  });

  it("Escape, and the same text typed again", async () => {
    const { user, field, release, router } = await early();
    await user.keyboard("{Escape}{Escape}");
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    await user.type(field(), "zalt");
    await release();
    expect(router.state.location.pathname).toBe("/");
    expect(await screen.findByText("Salt Road")).toBeInTheDocument();
  });

  it("closed and opened again with the text still in the field", async () => {
    const { user, field, release, router } = await early();
    await user.click(screen.getByLabelText("Other field"));
    await user.keyboard("{Meta>}k{/Meta}");
    expect(field()).toHaveValue("zalt");
    await release();
    expect(router.state.location.pathname).toBe("/");
    expect(await screen.findByText("Salt Road")).toBeInTheDocument();
    await user.keyboard("{Enter}"); // a new Enter counts again
    expect(router.state.location.pathname).toBe("/books/5");
  });

  it("commands do not run late either", async () => {
    const { user, release } = await early("sync with hardcover now");
    await user.click(screen.getByLabelText("Other field"));
    await release();
    expect(sent("POST", "/api/hardcover/sync/run")).toHaveLength(0);
  });

  it("Enter on a closed panel opens it and runs nothing", async () => {
    const { user, field, router } = setup({
      "GET /api/search": byName([{ kind: "book", total: 1, items: [bookHit(5, "Salt Road", 0.95)] }]),
      "GET /api/search/text": inside([]),
    });
    await user.type(field(), "zalt");
    await screen.findByText("Salt Road");
    await act(() => router.navigate("/highlights"));
    expect(field()).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(await screen.findByText("Salt Road")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/highlights");
  });
});

// Pass 4, F9: the Hardcover commands are the same guarded ones as in Settings.
describe("Hardcover commands", () => {
  const SAVE = "PUT /api/hardcover/sync/settings";
  const job = () => json({ id: 1, kind: "hardcover.sync", status: "queued" });

  function withSave(routes: Record<string, unknown>) {
    serve({ "GET /api/prefs/web.home.layout": () => apiError(404, "not found"), "GET /api/search": byName([]), "GET /api/search/text": inside([]), ...routes });
    function Save() {
      const save = useSaveSyncSettings();
      return <button onClick={() => save.mutate({} as SyncSettings)}>Save rules</button>;
    }
    renderAt(<><Save /><SearchBox /><Failures /></>, { url: "/" });
    return userEvent.setup();
  }
  async function command(user: ReturnType<typeof userEvent.setup>, text: string, label: string) {
    await user.type(screen.getByRole("combobox"), text);
    await user.click(await screen.findByText(label));
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
  }
  const run = () => sent("POST", "/api/hardcover/sync/run");

  it("a sync waits for a rule change that is still being saved", async () => {
    const saving = deferred<Response>();
    const user = withSave({ [SAVE]: () => saving.promise, "POST /api/hardcover/sync/run": job });
    await user.click(screen.getByText("Save rules"));
    await command(user, "sync with hardcover", "Sync with Hardcover now");
    await act(() => new Promise((r) => setTimeout(r, 30)));
    expect(run()).toHaveLength(0);
    saving.resolve(json({}));
    await waitFor(() => expect(run()).toHaveLength(1));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("a sync does not start when that save is refused, and says so", async () => {
    const saving = deferred<Response>();
    const user = withSave({ [SAVE]: () => saving.promise, "POST /api/hardcover/sync/run": job });
    await user.click(screen.getByText("Save rules"));
    await command(user, "sync with hardcover", "Sync with Hardcover now");
    saving.resolve(apiError(400, "bad rules"));
    const title = await screen.findByText("The sync did not start");
    expect(title.closest('[role="alert"]')).toHaveTextContent("a rule change could not be saved");
    // Trying the same again could never work, so it is not offered.
    expect(within(title.closest('[role="alert"]') as HTMLElement).queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    expect(run()).toHaveLength(0);
  });

  it("a refused sync is shown once", async () => {
    const user = withSave({ "POST /api/hardcover/sync/run": () => apiError(409, "Hardcover is not connected") });
    await command(user, "sync with hardcover", "Sync with Hardcover now");
    expect(await screen.findByText(/Hardcover is not connected/)).toBeInTheDocument();
    expect(screen.getAllByRole("alert")).toHaveLength(1);
  });

  it("a failed fetch is shown", async () => {
    const user = withSave({ "POST /api/hardcover/refresh": () => apiError(500, "disk full") });
    await command(user, "fetch from hardcover", "Fetch from Hardcover");
    expect(await screen.findByText("Could not fetch from Hardcover")).toBeInTheDocument();
    expect(sent("POST", "/api/hardcover/refresh")).toHaveLength(1);
  });
});

// Pass 4, F11: the server answers 30 books at a time; the rest is one row away.
describe("more books found inside", () => {
  const total = 65;
  const found = (r: Req): Response => {
    const offset = Number(r.query.get("offset"));
    const limit = Number(r.query.get("limit"));
    const n = r.query.get("q") === "moon" ? 40 : total;
    return json({
      query: r.query.get("q") ?? "",
      total: n,
      offset,
      items: Array.from({ length: Math.max(0, Math.min(limit, n - offset)) }, (_, i) => ({
        book: book({ id: offset + i + 1, title: `Find ${offset + i + 1}` }),
        chapters: 1,
        snippets: [{ page: 3, parts: [{ text: "the sea", hit: true }] }],
      })),
      index: { books: 99, indexed: 99, failed: 0, pages: 30, textBytes: 1000, sizeBytes: 100 },
    } satisfies TextSearchResult);
  };
  const offsets = () => sent("GET", "/api/search/text").map((r) => r.query.get("offset"));
  const on = () => screen.getAllByRole("option").find((o) => o.getAttribute("aria-selected") === "true")!;

  it("the mouse gets to every book, in the server's order, with the number shown", async () => {
    const { user, field, router } = setup({ "GET /api/search/text": found });
    await user.type(field(), "in:sea");
    expect(await screen.findByText("30 of 65 books")).toBeInTheDocument();
    await user.click(screen.getByText("Show more books"));
    expect(await screen.findByText("60 of 65 books")).toBeInTheDocument();
    await user.click(screen.getByText("Show more books"));
    expect(await screen.findByText("65 books")).toBeInTheDocument();
    expect(screen.queryByText("Show more books")).not.toBeInTheDocument();
    expect(screen.getAllByRole("option").map((o) => Number(/Find (\d+)/.exec(o.textContent!)![1]))).toEqual(
      Array.from({ length: 65 }, (_, i) => i + 1),
    );
    expect(offsets()).toEqual(["0", "30", "60"]);
    await user.click(screen.getByText("Find 31", { exact: false }));
    expect(router.state.location.pathname).toBe("/books/31");
  });

  it("the keyboard goes on at book 31 and opens it", async () => {
    const { user, field, router } = setup({ "GET /api/search/text": found });
    await user.type(field(), "in:sea");
    await screen.findByText("30 of 65 books");
    for (let i = 0; i < 30; i++) fireEvent.keyDown(field(), { key: "ArrowDown" });
    expect(on()).toHaveTextContent("Show more books");
    await user.keyboard("{Enter}");
    await screen.findByText("60 of 65 books");
    expect(on()).toHaveTextContent("Find 31");
    await user.keyboard("{Enter}");
    expect(router.state.location.pathname).toBe("/books/31");
  });

  it("a click on the row leaves the arrows working", async () => {
    const { user, field } = setup({ "GET /api/search/text": found });
    await user.type(field(), "in:sea");
    await user.click(await screen.findByText("Show more books"));
    await screen.findByText("60 of 65 books");
    expect(field()).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(on()).toHaveTextContent("Find 32");
  });

  it("a list scrolling under a resting mouse picks no row, a moving mouse does", async () => {
    const { user, field } = setup({ "GET /api/search/text": found });
    await user.type(field(), "in:sea");
    await screen.findByText("30 of 65 books");
    const rows = screen.getAllByRole("option");
    fireEvent.mouseMove(rows[4], { clientX: 50, clientY: 200 });
    fireEvent.mouseMove(rows[4], { clientX: 51, clientY: 200 });
    expect(on()).toBe(rows[4]);
    await user.keyboard("{ArrowDown}");
    fireEvent.mouseMove(rows[9], { clientX: 51, clientY: 200 }); // another row came under it
    expect(on()).toBe(rows[5]);
  });

  it("a new text starts at its first page", async () => {
    const { user, field } = setup({ "GET /api/search/text": found });
    await user.type(field(), "in:sea");
    await user.click(await screen.findByText("Show more books"));
    await screen.findByText("60 of 65 books");
    fireEvent.change(field(), { target: { value: "in:moon" } });
    expect(await screen.findByText("30 of 40 books")).toBeInTheDocument();
    expect(offsets()).toEqual(["0", "30", "0"]);
    expect(on()).toHaveTextContent("Find 1");
  });

  it("a failed page keeps the books, says so and can be tried again", async () => {
    let broken = true;
    const { user, field } = setup({
      "GET /api/search/text": (r: Req) => (broken && r.query.get("offset") === "30" ? apiError(500, "disk full") : found(r)),
    });
    await user.type(field(), "in:sea");
    await user.click(await screen.findByText("Show more books"));
    const row = await screen.findByText("Could not load more: disk full. Try again");
    expect(screen.getByText("30 of 65 books")).toBeInTheDocument();
    broken = false;
    await user.click(row);
    expect(await screen.findByText("60 of 65 books")).toBeInTheDocument();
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

  it("is placed again when something beside the field changes width", async () => {
    const watched: { el: Element; changed: () => void }[] = [];
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(private changed: () => void) {}
        observe(el: Element) {
          watched.push({ el, changed: this.changed });
        }
        disconnect() {}
      },
    );
    layout({ fieldLeft: 1100, panelWidth: 560, windowWidth: 1440 });
    const { user, field } = open();
    await user.click(field());
    expect(screen.getByRole("listbox")).toHaveStyle({ left: "-244px" });
    layout({ fieldLeft: 1120, panelWidth: 560, windowWidth: 1440 });
    const box = watched.find((w) => w.el.classList.contains("sbox"))!;
    box.changed();
    expect(screen.getByRole("listbox")).toHaveStyle({ left: "-264px" });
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
