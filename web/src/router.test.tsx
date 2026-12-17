// The app's routes (router.tsx): old /kobo, /sync, /jobs, /activity and /log addresses and /settings redirect to the settings pages; /books/:id is a page of its own.
import { act, render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "react-router";
import { beforeAll, describe, expect, it } from "vitest";
import { router } from "./router";
import { apiError, json, serve, type Req } from "./test/http";
import { fullBook, page } from "./test/data";
import { testQueryClient } from "./test/render";

// The shell and the pages load plenty; anything not listed answers 404, which they show as missing data.
function answer(r: Req): Response {
  if (r.path === "/api/books/42") return json(fullBook({ id: 42, title: "Quiet Harbour" }));
  if (r.path === "/api/books") return json(page([]));
  if (r.path === "/api/jobs") return json({ items: [] });
  if (r.path === "/api/review") return json({ items: [], total: 0, byKind: {} });
  return apiError(404, "not found");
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
    ["/jobs", "/settings/activity"],
    ["/activity", "/settings/activity"],
    ["/log", "/settings/log"],
  ])("%s moved into Settings at %s, keeping its filters", async (from, to) => {
    await go(`${from}?level=warn&q=kobo#top`);
    await waitFor(() => expect(at()).toBe(to));
    expect(router.state.location.search).toBe("?level=warn&q=kobo");
    expect(router.state.location.hash).toBe("#top");
    expect(screen.getByRole("navigation", { name: "Settings" })).toBeInTheDocument();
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

  it("shows a not-found page for unknown addresses", async () => {
    await go("/no/such/page");
    expect(await screen.findByText("This page does not exist.")).toBeInTheDocument();
  });
});
