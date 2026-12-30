// The app's routes (router.tsx): old /kobo, /sync, /jobs, /activity, /log and /settings/log addresses and /settings redirect to the settings pages; /books/:id is a page of its own.
import { act, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "react-router";
import { beforeAll, describe, expect, it } from "vitest";
import { router } from "./router";
import { apiError, json, noAnswer, serve, type Req } from "./test/http";
import { fullBook, page } from "./test/data";
import { testQueryClient } from "./test/render";

// The shell and the pages load plenty. These answer 404, which they show as missing data: which page opens is what counts here.
const MISSING = [
  "/api/books/42/related",
  "/api/books/42/shelves",
  "/api/books/42/stats",
  "/api/books/42/up-next",
  "/api/hardcover",
  "/api/hardcover/duplicates",
  "/api/hardcover/sync",
  "/api/highlights",
  "/api/jobs/tasks",
  "/api/kobo",
  "/api/kobo/activity",
  "/api/library/counts",
  "/api/logs",
  "/api/logs/settings",
  "/api/prefs/web.home.featured",
  "/api/prefs/web.home.layout",
  "/api/reader/42",
  "/api/reader/42/place",
  "/api/shelves",
];

function answer(r: Req): Response {
  if (r.method !== "GET") return noAnswer(r);
  if (r.path === "/api/books/42") return json(fullBook({ id: 42, title: "Quiet Harbour" }));
  if (r.path === "/api/books") return json(page([]));
  if (r.path === "/api/jobs") return json({ items: [] });
  if (r.path === "/api/review") return json({ items: [], total: 0, byKind: {} });
  if (r.path === "/api/review/counts") return json({ total: 0, byKind: {} });
  if (MISSING.includes(r.path)) return apiError(404, "not found");
  return noAnswer(r);
}

beforeAll(() => {
  // createBrowserRouter reads jsdom's location; start every test from home.
  window.history.replaceState(null, "", "/");
});

async function go(path: string) {
  serve(answer);
  render(
    <QueryClientProvider client={testQueryClient()}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  await act(() => router.navigate(path));
}

const at = () => router.state.location.pathname;

describe("routes", () => {
  it.each([
    ["/kobo", "/settings/kobo"],
    ["/sync", "/settings/hardcover"],
    ["/settings", "/settings/kobo"],
    ["/settings/sync", "/settings/hardcover"],
  ])("%s redirects to the settings page %s", async (from, to) => {
    await go(from);
    await waitFor(() => expect(at()).toBe(to));
    expect(screen.getByRole("navigation", { name: "Settings" })).toBeInTheDocument();
  });

  it.each([
    ["/jobs", "/settings/jobs"],
    ["/activity", "/settings/activity"],
    ["/log", "/settings/activity"],
    ["/settings/log", "/settings/activity"],
  ])("%s moved into Settings at %s, keeping its filters", async (from, to) => {
    await go(`${from}?level=warn&q=kobo#top`);
    await waitFor(() => expect(at()).toBe(to));
    expect(router.state.location.search).toBe("?level=warn&q=kobo");
    expect(router.state.location.hash).toBe("#top");
    expect(screen.getByRole("navigation", { name: "Settings" })).toBeInTheDocument();
  });

  it("Settings lists Jobs and Activity as sections of their own", async () => {
    await go("/settings/jobs");
    const nav = screen.getByRole("navigation", { name: "Settings" });
    const links = within(nav).getAllByRole("link").map((a) => [a.textContent, a.getAttribute("href")]);
    expect(links).toEqual([
      [expect.stringMatching(/^Kobo/), "/settings/kobo"],
      [expect.stringMatching(/^Hardcover sync/), "/settings/hardcover"],
      [expect.stringMatching(/^Jobs/), "/settings/jobs"],
      [expect.stringMatching(/^Activity/), "/settings/activity"],
      [expect.stringMatching(/^Server/), "/settings/server"],
    ]);
    expect(await screen.findByRole("heading", { level: 1, name: "Jobs" })).toBeInTheDocument();
    expect(within(nav).getByRole("link", { name: /^Jobs/ })).toHaveClass("active");
    expect(within(nav).getByRole("link", { name: /^Activity/ })).not.toHaveClass("active");
    expect(screen.queryByRole("navigation", { name: "Activity views" })).toBeNull();

    await act(() => router.navigate("/settings/activity"));
    expect(await screen.findByRole("heading", { level: 1, name: "Activity" })).toBeInTheDocument();
    expect(within(nav).getByRole("link", { name: /^Activity/ })).toHaveClass("active");
    expect(within(nav).getByRole("link", { name: /^Jobs/ })).not.toHaveClass("active");
  });

  it("/shelves redirects to the Shelves tab of the library", async () => {
    await go("/shelves");
    await waitFor(() => expect(at()).toBe("/library/shelves"));
  });

  it("replaces the old address instead of adding a history entry", async () => {
    await go("/");
    const before = window.history.length;
    await act(() => router.navigate("/kobo"));
    await waitFor(() => expect(at()).toBe("/settings/kobo"));
    expect(window.history.length).toBe(before + 1);
  });

  it("shows a book as a page of its own, not on top of the library", async () => {
    await go("/books/42");
    expect(await screen.findByRole("heading", { level: 1, name: "Quiet Harbour" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { level: 1, name: "Library" })).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Library views" })).toBeNull();
    expect(at()).toBe("/books/42");
  });

  it("opens the web reader as a window of its own, without the app's bar", async () => {
    await go("/read/42");
    await waitFor(() => expect(document.querySelector(".reader")).not.toBeNull());
    expect(screen.queryByRole("navigation")).toBeNull();
    expect(screen.queryByText("This page does not exist.")).toBeNull();
    expect(at()).toBe("/read/42");
  });

  it("shows a not-found page for unknown addresses", async () => {
    await go("/no/such/page");
    expect(await screen.findByText("This page does not exist.")).toBeInTheDocument();
  });
});
