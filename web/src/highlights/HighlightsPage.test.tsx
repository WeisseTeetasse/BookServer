// The Highlights page: quote cards from the Kobo with search, starred, by
// book and the 30-day trash; starring, deleting and restoring are optimistic;
// Hardcover quotes are off by default and set here.
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { HighlightsPage } from "./HighlightsPage";
import type { Highlight, HighlightSettings } from "../api/highlights";
import { apiError, deferred, json, noAnswer, sent, serve, write, writes, type Req } from "../test/http";
import { renderAt } from "../test/render";

const hl = (id: number, p: Partial<Highlight> = {}): Highlight => ({
  id,
  bookId: 1,
  bookTitle: "Quiet Harbour",
  authors: ["Ada Example"],
  coverVersion: 1,
  kind: "highlight",
  text: `Made-up line number ${id}`,
  note: null,
  color: null,
  chapterTitle: null,
  position: null,
  pageLabel: null,
  pageSource: null,
  starred: false,
  deviceName: "Kobo",
  source: "kobo",
  createdAt: "2026-12-10T10:00:00Z",
  updatedAt: "2026-12-10T10:00:00Z",
  deletedAt: null,
  deletedBy: null,
  onHardcover: false,
  hardcoverLinked: true,
  hardcoverSentAt: null,
  ...p,
});

const LIVE = [
  hl(1, { pageLabel: "12", chapterTitle: "Seven: Loyalties", note: "my own note" }),
  hl(2, { bookId: 2, bookTitle: "Night Ferry", authors: ["Ben Sample"], starred: true, chapterTitle: "The Crossing", position: 0.617 }),
  hl(3, { pageLabel: "40", pageSource: "estimate" }),
];
const TRASH = [hl(4, { deletedAt: "2026-12-15T10:00:00Z", deletedBy: "kobo" })];

type Opts = {
  live?: Highlight[];
  list?: (r: Req) => Response | Promise<Response> | undefined;
  patch?: (r: Req) => Response | Promise<Response>;
  del?: (r: Req) => Response | Promise<Response>;
  hc?: (r: Req) => Response | Promise<Response>;
  settings?: HighlightSettings;
  putSettings?: (r: Req) => Promise<Response>;
};

function setup(o: Opts = {}) {
  const live = o.live ?? LIVE;
  let settings: HighlightSettings = o.settings ?? { hardcoverQuotes: "off", hardcoverPrivacy: "private" };
  serve((r) => {
    let m: RegExpMatchArray | null;
    if (r.method === "GET" && r.path === "/api/highlights") {
      const custom = o.list?.(r);
      if (custom) return custom;
      let items = r.query.get("trash") === "true" ? TRASH : live;
      if (r.query.get("starred") === "true") items = items.filter((h) => h.starred);
      const q = r.query.get("q");
      if (q) items = items.filter((h) => h.text.includes(q) || h.bookTitle.includes(q));
      return json({ items, total: items.length });
    }
    if (r.method === "GET" && r.path === "/api/highlights/summary")
      return json({ highlights: live.length, books: new Set(live.map((h) => h.bookId)).size, starred: live.filter((h) => h.starred).length, trash: TRASH.length });
    if (r.method === "GET" && r.path === "/api/highlights/settings") return json(settings);
    if (r.method === "PUT" && r.path === "/api/highlights/settings") {
      if (o.putSettings) return o.putSettings(r).then((res) => ((settings = r.body as HighlightSettings), res));
      settings = r.body as HighlightSettings;
      return json(settings);
    }
    if (r.method === "PATCH" && (m = r.path.match(/^\/api\/highlights\/(\d+)$/)))
      return o.patch ? o.patch(r) : json({ ...live.find((h) => h.id === Number(m![1])), ...(r.body as object) });
    if (r.method === "DELETE" && /^\/api\/highlights\/\d+$/.test(r.path)) return o.del ? o.del(r) : new Response(null, { status: 204 });
    if (/^(POST|DELETE)$/.test(r.method) && /^\/api\/highlights\/\d+\/hardcover$/.test(r.path) && o.hc) return o.hc(r);
    if (r.method === "POST" && /^\/api\/highlights\/\d+\/restore$/.test(r.path)) return json(TRASH[0]);
    return noAnswer(r);
  });
  const user = userEvent.setup();
  return { ...renderAt(<HighlightsPage />, { url: "/highlights" }), user };
}

const card = (text: string) => screen.getByText(text).closest("figure") as HTMLElement;
const show = () => screen.getByRole("radiogroup", { name: "Show" });

describe("highlights page", () => {
  it("shows every highlight with its book, page and note, and the totals", async () => {
    setup();
    expect(await screen.findByText("Made-up line number 1")).toBeInTheDocument();
    expect(screen.getByText("3 from 2 books")).toBeInTheDocument();
    const first = card("Made-up line number 1");
    expect(within(first).getByText("p. 12")).toBeInTheDocument();
    expect(within(first).getByText("Seven: Loyalties")).toBeInTheDocument();
    // Without a page number: the percent, with the chapter all the same.
    expect(within(card("Made-up line number 2")).getByText("62 %")).toBeInTheDocument();
    expect(within(card("Made-up line number 2")).getByText("The Crossing")).toBeInTheDocument();
    expect(within(first).getByText("my own note")).toBeInTheDocument();
    expect(within(first).getByRole("link", { name: /Quiet Harbour/ })).toHaveAttribute("href", "/books/1");
    // An estimated page is marked as such.
    expect(within(card("Made-up line number 3")).getByText("p. ~40")).toBeInTheDocument();
    expect(within(show()).getByRole("radio", { name: /Starred/ })).toHaveTextContent("1");
  });

  it("says where each highlight was made, and what deleting it means", async () => {
    setup({ live: [hl(1), hl(2, { source: "web", deviceName: null })] });
    await screen.findByText("Made-up line number 1");
    const kobo = within(card("Made-up line number 1"));
    const web = within(card("Made-up line number 2"));
    expect(kobo.getByText(/· Kobo$/)).toBeInTheDocument();
    expect(web.getByText(/· Web reader$/)).toBeInTheDocument();
    expect(kobo.getByRole("button", { name: "Delete" })).toHaveAttribute("title", "Delete here (stays on the Kobo)");
    expect(web.getByRole("button", { name: "Delete" })).toHaveAttribute("title", "Delete");
  });

  it("stars at once and sends the change", async () => {
    const answer = deferred<Response>();
    const { user } = setup({ patch: () => answer.promise });
    await screen.findByText("Made-up line number 1");
    expect(within(card("Made-up line number 1")).getByRole("button", { name: "Star" })).not.toHaveClass("on");
    await user.click(within(card("Made-up line number 1")).getByRole("button", { name: "Star" }));
    expect(within(card("Made-up line number 1")).getByRole("button", { name: "Unstar" })).toHaveAttribute("aria-pressed", "true");
    // "on" is what draws the star filled.
    expect(within(card("Made-up line number 1")).getByRole("button", { name: "Unstar" })).toHaveClass("on");
    await waitFor(() => expect(sent("PATCH", "/api/highlights/1")[0]?.body).toEqual({ starred: true }));
    answer.resolve(json({ ...LIVE[0], starred: true }));
  });

  it("deleting removes the card at once and sends DELETE", async () => {
    const answer = deferred<Response>();
    const { user } = setup({ del: () => answer.promise });
    await screen.findByText("Made-up line number 1");
    await user.click(within(card("Made-up line number 1")).getByRole("button", { name: "Delete" }));
    expect(screen.queryByText("Made-up line number 1")).toBeNull();
    await waitFor(() => expect(sent("DELETE", "/api/highlights/1")).toHaveLength(1));
    answer.resolve(new Response(null, { status: 204 }));
  });

  it("the trash lists deleted highlights, says who deleted them, and restores", async () => {
    const { user } = setup();
    await screen.findByText("Made-up line number 1");
    await user.click(within(show()).getByRole("radio", { name: /Trash/ }));
    expect(await screen.findByText("Made-up line number 4")).toBeInTheDocument();
    expect(sent("GET", "/api/highlights").at(-1)?.query.get("trash")).toBe("true");
    expect(screen.getByText(/stay here for 30 days/)).toBeInTheDocument();
    expect(within(card("Made-up line number 4")).getByText(/deleted on the Kobo/)).toBeInTheDocument();
    await user.click(within(card("Made-up line number 4")).getByRole("button", { name: "Restore" }));
    await waitFor(() => expect(sent("POST", "/api/highlights/4/restore")).toHaveLength(1));
  });

  it("Starred asks the server for starred highlights only", async () => {
    const { user } = setup();
    await screen.findByText("Made-up line number 1");
    await user.click(within(show()).getByRole("radio", { name: /Starred/ }));
    await waitFor(() => expect(screen.queryByText("Made-up line number 1")).toBeNull());
    expect(screen.getByText("Made-up line number 2")).toBeInTheDocument();
    expect(sent("GET", "/api/highlights").at(-1)?.query.get("starred")).toBe("true");
  });

  it("searches on the server as you type", async () => {
    const { user } = setup();
    await screen.findByText("Made-up line number 1");
    await user.type(screen.getByRole("searchbox", { name: "Search highlights" }), "Ferry");
    await waitFor(() => expect(screen.queryByText("Made-up line number 1")).toBeNull());
    expect(screen.getByText("Made-up line number 2")).toBeInTheDocument();
    expect(sent("GET", "/api/highlights").at(-1)?.query.get("q")).toBe("Ferry");
  });

  it("says when a search matches nothing", async () => {
    const { user } = setup();
    await screen.findByText("Made-up line number 1");
    await user.type(screen.getByRole("searchbox", { name: "Search highlights" }), "zzz");
    expect(await screen.findByText("No highlight matches")).toBeInTheDocument();
  });

  it("By book groups the highlights under their book", async () => {
    const { user } = setup({ live: [hl(1), hl(3), hl(2, { bookId: 2, bookTitle: "Night Ferry", authors: ["Ben Sample"] })] });
    await screen.findByText("Made-up line number 1");
    await user.click(within(screen.getByRole("radiogroup", { name: "Order" })).getByRole("radio", { name: "By book" }));
    const harbour = await screen.findByRole("heading", { name: /Quiet Harbour/ });
    expect(harbour).toHaveTextContent("Ada Example · 2");
    expect(screen.getByRole("heading", { name: /Night Ferry/ })).toHaveTextContent("Ben Sample · 1");
    expect(sent("GET", "/api/highlights").at(-1)?.query.get("sort")).toBe("book");
  });

  it("explains how highlights get here when there are none", async () => {
    setup({ live: [] });
    expect(await screen.findByText("No highlights yet")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Kobo settings" })).toHaveAttribute("href", "/settings/kobo");
  });

  it("says so when the list cannot be loaded", async () => {
    setup({ list: () => apiError(500, "database is locked") });
    expect(await screen.findByText("The highlights could not be loaded")).toBeInTheDocument();
  });

  it("quote settings are saved one after the other, so the last pick is the one kept (BS-49)", async () => {
    const first = deferred<Response>();
    let puts = 0;
    const { user } = setup({ putSettings: (r) => (++puts === 1 ? first.promise : Promise.resolve(json(r.body))) });
    await user.selectOptions(await screen.findByRole("combobox", { name: /Quotes to Hardcover/ }), "starred");
    await user.selectOptions(screen.getByRole("combobox", { name: "Who sees them on Hardcover" }), "public");
    await new Promise((r) => setTimeout(r, 50));
    expect(sent("PUT", "/api/highlights/settings")).toHaveLength(1);
    first.resolve(json({ hardcoverQuotes: "starred", hardcoverPrivacy: "private" }));
    await waitFor(() => expect(sent("PUT", "/api/highlights/settings")).toHaveLength(2));
    expect(sent("PUT", "/api/highlights/settings")[1].body).toEqual({ hardcoverQuotes: "starred", hardcoverPrivacy: "public" });
    expect(screen.getByRole("combobox", { name: "Who sees them on Hardcover" })).toHaveValue("public");
  });

  it("Hardcover quotes are off by default; choosing one saves it; who sees them can always be set", async () => {
    const { user } = setup();
    const quotes = await screen.findByRole("combobox", { name: /Quotes to Hardcover/ });
    expect(quotes).toHaveValue("off");
    expect(screen.getByRole("combobox", { name: "Who sees them on Hardcover" })).toHaveValue("private");
    await user.selectOptions(quotes, "starred");
    await waitFor(() =>
      expect(sent("PUT", "/api/highlights/settings")[0]?.body).toEqual({ hardcoverQuotes: "starred", hardcoverPrivacy: "private" }),
    );
    const privacy = await screen.findByRole("combobox", { name: "Who sees them on Hardcover" });
    await user.selectOptions(privacy, "followers");
    await waitFor(() =>
      expect(sent("PUT", "/api/highlights/settings")[1]?.body).toEqual({ hardcoverQuotes: "starred", hardcoverPrivacy: "followers" }),
    );
  });

  describe("send to Hardcover", () => {
    const URL1 = "/api/highlights/1/hardcover";
    const line = "Made-up line number 1";
    const btn = (name: string) => within(card(line)).getByRole("button", { name });

    it("sends one highlight once, shows it is under way, then that it is there", async () => {
      const answer = deferred<Response>();
      const live = [hl(1), hl(2)];
      const { user } = setup({ live, hc: () => answer.promise });
      await screen.findByText(line);
      await user.click(btn("Send to Hardcover"));
      expect(btn("Sending to Hardcover")).toHaveAttribute("aria-busy", "true");
      await user.click(btn("Sending to Hardcover"));
      live[0] = hl(1, { onHardcover: true, hardcoverSentAt: "2026-12-19T10:00:00Z" });
      answer.resolve(json(live[0]));
      await waitFor(() => expect(btn("Remove from Hardcover").title).toMatch(/^Sent to Hardcover on .*2026/));
      expect(writes()).toEqual([write("POST", URL1)]); // the contract has no body for it
      expect(within(card("Made-up line number 2")).getByRole("button", { name: "Send to Hardcover" })).toBeInTheDocument();
    });

    it("takes it off again", async () => {
      const live = [hl(1, { onHardcover: true })];
      const { user } = setup({ live, hc: () => ((live[0] = hl(1)), json(live[0])) });
      await screen.findByText(line);
      await user.click(btn("Remove from Hardcover"));
      await waitFor(() => expect(btn("Send to Hardcover")).toBeInTheDocument());
      expect(writes()).toEqual([write("DELETE", URL1)]);
    });

    it("says why it failed and tries again", async () => {
      const live = [hl(1)];
      let down = true;
      const { user } = setup({
        live,
        hc: () => {
          if (down) return apiError(502, "Hardcover did not answer");
          live[0] = hl(1, { onHardcover: true });
          return json(live[0]);
        },
      });
      await screen.findByText(line);
      await user.click(btn("Send to Hardcover"));
      expect(await screen.findByRole("alert")).toHaveTextContent("Not sent to Hardcover: Hardcover did not answer.");
      expect(writes()).toEqual([write("POST", URL1)]); // not repeated by itself
      down = false;
      await user.click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(btn("Remove from Hardcover")).toBeInTheDocument());
      expect(screen.queryByRole("alert")).toBeNull();
      expect(writes()).toEqual([write("POST", URL1), write("POST", URL1)]);
    });

    it("cannot send from a book that is not linked, and says so", async () => {
      const { user } = setup({ live: [hl(1, { hardcoverLinked: false })] });
      await screen.findByText(line);
      expect(btn("Send to Hardcover")).toHaveAttribute("aria-disabled", "true");
      expect(btn("Send to Hardcover")).toHaveAttribute("title", "Not linked to Hardcover");
      await user.click(btn("Send to Hardcover"));
      expect(screen.getByRole("status")).toHaveTextContent("not linked to Hardcover yet");
      expect(writes()).toEqual([]);
    });

    it("offers nothing in the trash", async () => {
      const { user } = setup();
      await screen.findByText(line);
      await user.click(within(show()).getByRole("radio", { name: /Trash/ }));
      const trashed = within((await screen.findByText("Made-up line number 4")).closest("figure") as HTMLElement);
      expect(trashed.queryByRole("button", { name: /Hardcover/ })).toBeNull();
    });
  });
});

describe("loading more at the end of the list", () => {
  // The end of a short list is always in view, as a browser reports it to every new observer.
  class InView {
    constructor(private cb: IntersectionObserverCallback) {}
    observe(target: Element) {
      setTimeout(() => this.cb([{ isIntersecting: true, target } as IntersectionObserverEntry], this as unknown as IntersectionObserver));
    }
    unobserve() {}
    disconnect() {}
  }
  afterEach(() => vi.unstubAllGlobals());

  const pages = (fails: () => boolean) => {
    vi.stubGlobal("IntersectionObserver", InView);
    return setup({
      list: (r) => {
        const offset = Number(r.query.get("offset") ?? 0);
        if (offset > 0 && fails()) return Promise.reject(new TypeError("Load failed"));
        return json({ items: [hl(offset + 1), hl(offset + 2)], total: 6 });
      },
    });
  };
  const more = () => sent("GET", "/api/highlights").filter((r) => Number(r.query.get("offset") ?? 0) > 0);
  const pause = () => act(() => new Promise((r) => setTimeout(r, 150)));

  it("loads page after page while the end is in view, each once", async () => {
    pages(() => false);
    expect(await screen.findByText("Made-up line number 6")).toBeInTheDocument();
    await pause();
    expect(more().map((r) => r.query.get("offset"))).toEqual(["2", "4"]);
  });

  it("asks once while the server is down, keeps the list, and goes on after Try again", async () => {
    let down = true;
    const { user } = pages(() => down);
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load more: the server did not answer.");
    await pause();
    expect(more()).toHaveLength(1);
    expect(screen.getByText("Made-up line number 1")).toBeInTheDocument();
    down = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Made-up line number 6")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("retries a background failure from the first page and keeps cached items", async () => {
    let down = false;
    const offsets: number[] = [];
    const { user, qc } = setup({
      list: (r) => {
        offsets.push(Number(r.query.get("offset") ?? 0));
        return down ? Promise.reject(new TypeError("Load failed")) : json({ items: [hl(1)], total: 3 });
      },
    });
    await screen.findByText("Made-up line number 1");
    down = true;
    await act(() => qc.invalidateQueries());
    expect(screen.getByText("Made-up line number 1")).toBeInTheDocument();
    expect(screen.queryByText(/Could not load more/)).toBeNull();
    down = false;
    await user.click(await screen.findByRole("button", { name: "Try again" }));
    await waitFor(() => expect(offsets).toEqual([0, 0, 0]));
  });

  it("goes on by itself once the live stream is back", async () => {
    let down = true;
    const { qc } = pages(() => down);
    await screen.findByRole("alert");
    down = false;
    await act(() => qc.invalidateQueries()); // what the stream's return does
    expect(await screen.findByText("Made-up line number 6")).toBeInTheDocument();
  });
});
