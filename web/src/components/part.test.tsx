// Parts of the app that load later, when the server was updated or is away meanwhile.
import { act, render, screen } from "@testing-library/react";
import { createMemoryRouter, Outlet, RouterProvider } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { loadPart, PartFailed } from "./part";

const gone = new TypeError("Importing a module script failed.");
const answer = (res: () => Promise<Response>) => vi.stubGlobal("fetch", vi.fn(res));

beforeEach(() => {
  window.history.replaceState(null, "", "/library");
  answer(async () => new Response("<!doctype html>"));
});

describe("loadPart", () => {
  it("gives what was loaded", async () => {
    const open = vi.fn();
    expect(await loadPart(async () => 7, "/stats", open)).toBe(7);
    expect(open).not.toHaveBeenCalled();
  });

  it("opens the page anew when the part is gone after an update", async () => {
    const opened = await new Promise<string>((open) => void loadPart(() => Promise.reject(gone), "/stats", open));
    expect(opened).toBe("/stats");
  });

  it("fails when the window was just opened at that page", async () => {
    window.history.replaceState(null, "", "/stats");
    const open = vi.fn();
    await expect(loadPart(() => Promise.reject(gone), "/stats", open)).rejects.toBe(gone);
    expect(open).not.toHaveBeenCalled();
  });

  it("fails while the server is away or answers with an error", async () => {
    const open = vi.fn();
    answer(() => Promise.reject(new TypeError("Load failed")));
    await expect(loadPart(() => Promise.reject(gone), "/stats", open)).rejects.toBe(gone);
    answer(async () => new Response("", { status: 502 }));
    await expect(loadPart(() => Promise.reject(gone), "/stats", open)).rejects.toBe(gone);
    expect(open).not.toHaveBeenCalled();
  });
});

it("says so in the page's place, and the rest of the app stays", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  answer(() => Promise.reject(new TypeError("Load failed")));
  const router = createMemoryRouter([
    {
      element: (
        <>
          <nav>Menu</nav>
          <Outlet />
        </>
      ),
      children: [
        { path: "/", element: <p>Home</p> },
        { errorElement: <PartFailed what="The Stats pages" />, children: [{ path: "/stats", lazy: async () => ({ Component: await loadPart<() => null>(() => Promise.reject(gone), "/stats") }) }] },
      ],
    },
  ]);
  render(<RouterProvider router={router} />);
  await act(() => router.navigate("/stats"));
  expect(await screen.findByText("The Stats pages could not be loaded")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  expect(screen.getByText("Menu")).toBeInTheDocument();
});
