// Search in this book: the hits of the app's search and of the panel's own
// open at their words, through GET /reader/{bookId}/find.
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import type { BookTextSearchResult, TextSnippet } from "../api/search";
import { keys } from "../api/keys";
import { apiError, deferred, json, sent, serve, type Req } from "../test/http";
import { renderAt, testQueryClient } from "../test/render";
import { ReaderContext, type Panel, type Reader } from "./context";
import { entryOf, SearchPanel } from "./SearchPanel";

const one = "OEBPS/one.xhtml";
const two = "OEBPS/two.xhtml";
const passage = (chapter: string, file: string, match: number, text: string): TextSnippet => ({
  page: 1, chapter, file, match, parts: [{ text: `${text} ` }, { text: "lantern", hit: true }],
});
const hits = [passage("Harbour", one, 0, "the first"), passage("Harbour", one, 3, "the second"), passage("Road", two, 0, "the last")];

/** Where the server says a hit is: told apart by chapter and number. */
const rangeOf = (file: string, match: number) =>
  ({ file, start: { span: `kobo.${match}.1`, char: 4 }, end: { span: `kobo.${match}.1`, char: 11 } });

const results = (r: Req) =>
  json({ query: r.query.get("q")!, indexed: true, matches: 3, items: hits } satisfies BookTextSearchResult);
const found = (r: Req) => json(rangeOf(r.query.get("file")!, Number(r.query.get("match"))));

function setup({ url = "/read/7", panel: first = null as Panel | null, routes = {} as Record<string, unknown>, chapters = [one, two] } = {}) {
  serve({ "GET /api/books/7/text-search": results, "GET /api/reader/7/find": found, ...routes });
  const lookUp = vi.fn<Reader["lookUp"]>();
  const setMarks = vi.fn<Reader["setMarks"]>();
  const qc = testQueryClient();
  qc.setQueryData(keys.readerBook(7), { title: "T", sha: "s", contents: [], chapters: chapters.map((file) => ({ file })) });
  function Window() {
    const [panel, openPanel] = useState<Panel | null>(first);
    return (
      <ReaderContext.Provider value={{ bookId: 7, engine: null, panel, openPanel, lookUp, setMarks }}>
        <button type="button" onClick={() => openPanel("search")}>magnifier</button>
        <SearchPanel />
      </ReaderContext.Provider>
    );
  }
  const view = renderAt(<Window />, { url, path: "/read/:bookId", qc });
  const user = userEvent.setup();
  const field = () => screen.getByRole("textbox", { name: "Search in this book" });
  const hitButton = (text: string) => screen.getByRole("button", { name: new RegExp(text) });
  return { ...view, user, field, hitButton, lookUp, setMarks };
}

const finds = () => sent("GET", "/api/reader/7/find").map((r) => [r.query.get("q"), r.query.get("file"), r.query.get("match")]);
const marked = (file: string, match: number) => ({ id: "search-hit", range: rangeOf(file, match), style: "hit" });

describe("a hit of the app's search", () => {
  const url = `/read/7?${new URLSearchParams({ q: "lantern", file: one, match: "3", keep: "me" })}`;

  it("is looked up and marked, with the panel closed, and leaves the address", async () => {
    const { lookUp, setMarks, router } = setup({ url });
    await waitFor(() => expect(lookUp).toHaveBeenCalled());
    expect(finds()).toEqual([["lantern", one, "3"]]);
    expect(lookUp.mock.calls).toEqual([[{ kind: "range", range: rangeOf(one, 3) }]]);
    expect(setMarks.mock.calls).toEqual([["search", [marked(one, 3)]]]);
    expect(router.state.location.search).toBe("?keep=me");
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("is the selected one when the panel is opened", async () => {
    const { user, field, hitButton, lookUp } = setup({ url });
    await waitFor(() => expect(lookUp).toHaveBeenCalled());
    await user.click(screen.getByRole("button", { name: "magnifier" }));
    await screen.findByText("3 places");
    expect(field()).toHaveValue("lantern");
    expect(hitButton("the second")).toHaveAttribute("aria-current", "true");
    expect(hitButton("the first")).not.toHaveAttribute("aria-current");
  });

  it("opens its chapter when the words cannot be marked, and says so", async () => {
    const { lookUp, setMarks } = setup({ url, routes: { "GET /api/reader/7/find": () => apiError(404, "not there") } });
    expect(await screen.findByRole("alert")).toHaveTextContent("These words could not be marked. This is their chapter.");
    expect(lookUp.mock.calls).toEqual([[{ kind: "href", file: one }]]);
    expect(setMarks.mock.calls).toEqual([["search", []]]);
  });

  it("goes nowhere in a book that no longer has that chapter", async () => {
    const { lookUp } = setup({ url, chapters: [two], routes: { "GET /api/reader/7/find": () => apiError(404, "not there") } });
    expect(await screen.findByRole("alert")).toHaveTextContent("The book has changed since this search.");
    expect(lookUp).not.toHaveBeenCalled();
  });

  it("says when the server does not answer", async () => {
    const { lookUp } = setup({ url, routes: { "GET /api/reader/7/find": () => apiError(500) } });
    expect(await screen.findByRole("alert")).toHaveTextContent("The server did not answer.");
    expect(lookUp).not.toHaveBeenCalled();
  });
});

describe("searching in the panel", () => {
  it("lists the hits with their chapter and opens the one clicked", async () => {
    const { user, field, hitButton, lookUp, setMarks } = setup({ panel: "search" });
    expect(field()).toHaveFocus();
    await user.type(field(), "lantern");
    expect(await screen.findByText("3 places")).toBeInTheDocument();
    expect(sent("GET", "/api/books/7/text-search").map((r) => r.query.get("q"))).toEqual(["lantern"]);
    expect(hitButton("the last")).toHaveTextContent("Roadthe last lantern");
    await user.click(hitButton("the last"));
    await waitFor(() => expect(lookUp).toHaveBeenCalled());
    expect(finds()).toEqual([["lantern", two, "0"]]);
    expect(setMarks).toHaveBeenLastCalledWith("search", [marked(two, 0)]);
    expect(hitButton("the last")).toHaveAttribute("aria-current", "true");
  });

  it("steps from hit to hit with Enter, Shift+Enter and the arrows, round the ends", async () => {
    const { user, field, lookUp } = setup({ panel: "search" });
    await user.type(field(), "lantern");
    await screen.findByText("3 places");
    for (const keys_ of ["{Enter}", "{Enter}", "{Enter}", "{Enter}", "{Shift>}{Enter}{/Shift}", "{ArrowDown}", "{ArrowUp}"]) {
      await user.type(field(), keys_);
      await waitFor(() => expect(finds()).toHaveLength(lookUp.mock.calls.length));
    }
    expect(finds().map((f) => `${f[1] === one ? 1 : 2}:${f[2]}`)).toEqual(["1:0", "1:3", "2:0", "1:0", "2:0", "1:0", "2:0"]);
  });

  it("opens the first hit of the new words when Enter comes before they are answered", async () => {
    const { user, field, lookUp } = setup({ panel: "search" });
    await user.type(field(), "lantern{Enter}"); // well inside the 200 ms
    await waitFor(() => expect(lookUp).toHaveBeenCalledTimes(1));
    expect(finds()).toEqual([["lantern", one, "0"]]);
  });

  it("goes to the last hit asked for, however late an earlier answer is", async () => {
    const slow = deferred<Response>();
    const { user, field, hitButton, lookUp } = setup({
      panel: "search",
      routes: { "GET /api/reader/7/find": (r: Req) => (r.query.get("match") === "3" ? slow.promise : found(r)) },
    });
    await user.type(field(), "lantern");
    await screen.findByText("3 places");
    await user.click(hitButton("the second"));
    await user.click(hitButton("the last"));
    await waitFor(() => expect(lookUp).toHaveBeenCalled());
    slow.resolve(json(rangeOf(one, 3)));
    await new Promise((r) => setTimeout(r, 30));
    expect(lookUp.mock.calls).toEqual([[{ kind: "range", range: rangeOf(two, 0) }]]);
  });

  it("opens nothing when the words were changed before the hit was found, and says nothing", async () => {
    for (const answer of [json(rangeOf(one, 3)), apiError(500)]) {
      const slow = deferred<Response>();
      const { user, field, hitButton, lookUp, unmount } = setup({ panel: "search", routes: { "GET /api/reader/7/find": () => slow.promise } });
      await user.type(field(), "lantern");
      await screen.findByText("3 places");
      await user.click(hitButton("the second"));
      await user.clear(field());
      slow.resolve(answer);
      await new Promise((r) => setTimeout(r, 30));
      expect(lookUp).not.toHaveBeenCalled();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      unmount();
    }
  });

  it("opens the hit that was clicked although the panel was closed since", async () => {
    const slow = deferred<Response>();
    const { user, field, hitButton, lookUp } = setup({ panel: "search", routes: { "GET /api/reader/7/find": () => slow.promise } });
    await user.type(field(), "lantern");
    await screen.findByText("3 places");
    await user.click(hitButton("the second"));
    await user.type(field(), "{Escape}");
    slow.resolve(json(rangeOf(one, 3)));
    await waitFor(() => expect(lookUp).toHaveBeenCalledTimes(1));
  });

  it("opens nothing after Enter and then Escape, before the search was answered", async () => {
    const slow = deferred<Response>();
    const { user, field, lookUp } = setup({
      panel: "search",
      routes: { "GET /api/books/7/text-search": (r: Req) => slow.promise.then(() => results(r)) },
    });
    await user.type(field(), "lantern{Enter}");
    await waitFor(() => expect(sent("GET", "/api/books/7/text-search")).toHaveLength(1));
    await user.type(field(), "{Escape}");
    slow.resolve(json({}));
    await new Promise((r) => setTimeout(r, 50));
    await user.click(screen.getByRole("button", { name: "magnifier" }));
    expect(await screen.findByText("3 places")).toBeInTheDocument();
    expect(finds()).toEqual([]);
    expect(lookUp).not.toHaveBeenCalled();
  });

  it("says when there is nothing, and when the book's text is not there yet", async () => {
    const { user, field } = setup({
      panel: "search",
      routes: {
        "GET /api/books/7/text-search": (r: Req) =>
          json({ query: r.query.get("q")!, indexed: r.query.get("q") !== "early", matches: 0, items: [] }),
      },
    });
    await user.type(field(), "windmill");
    expect(await screen.findByText("Nothing found for “windmill”.")).toBeInTheDocument();
    await user.clear(field());
    await user.type(field(), "early");
    expect(await screen.findByText("The text of this book is not searchable yet.")).toBeInTheDocument();
  });

  it("closes on Escape", async () => {
    const { user, field } = setup({ panel: "search" });
    await user.type(field(), "{Escape}");
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });
});

describe("the list's entry for a hit", () => {
  it("is its own, else the last one of its chapter that starts before it", () => {
    expect(entryOf(hits, { file: one, match: 3 })).toBe(1);
    expect(entryOf(hits, { file: one, match: 2 })).toBe(0);
    expect(entryOf(hits, { file: one, match: 9 })).toBe(1);
    expect(entryOf(hits, { file: two, match: 0 })).toBe(2);
    expect(entryOf(hits, { file: "OEBPS/three.xhtml", match: 0 })).toBe(-1);
  });
});
