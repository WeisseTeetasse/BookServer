// Settings > Activity, the log: the filters are asked of the server (and kept
// in the address), a line can be opened and copied for a bug report.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useLocation } from "react-router";
import { LogPage } from "./LogPage";
import type { LogEntry } from "../api/logs";
import { json, noAnswer, sent, serve } from "../test/http";
import { renderAt } from "../test/render";

const ENTRY: LogEntry = {
  id: 9,
  at: "2026-12-18T17:40:05Z",
  level: "error",
  area: "import",
  code: "IMP-110",
  message: "Could not read the file",
  bookId: 7,
  details: { file: "tide.epub" },
};
const AREAS = [
  { id: "import", label: "Uploads" },
  { id: "kobo", label: "Kobo" },
];

function setup(url = "/settings/activity") {
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "GET /api/logs":
        return json({ items: [ENTRY], areas: AREAS });
      case "GET /api/logs/settings":
        return json({ level: "info", keepDays: 14, forcedDebug: false });
      case "GET /api/hardcover/duplicates":
        return json({ items: [] });
    }
    return noAnswer(r);
  });
  const user = userEvent.setup();
  let search = "";
  function Address() {
    search = useLocation().search;
    return null;
  }
  renderAt(
    <>
      <LogPage />
      <Address />
    </>,
    { url, path: "/settings/activity" },
  );
  /** What the latest request asked for. */
  const asked = () => Object.fromEntries(sent("GET", "/api/logs").at(-1)!.query);
  return { user, asked, address: () => search };
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("log filters", () => {
  it("ask the server for the chosen level and areas, and drop them again", async () => {
    const t = setup();
    await screen.findByText("Could not read the file");
    expect(t.asked()).toEqual({ level: "info", limit: "300" });

    await t.user.click(within(screen.getByRole("group", { name: "Show" })).getByRole("button", { name: "Errors" }));
    await waitFor(() => expect(t.asked()).toEqual({ level: "error", limit: "300" }));
    expect(t.address()).toBe("?level=error");

    await t.user.click(screen.getByRole("button", { name: "Uploads" }));
    await t.user.click(screen.getByRole("button", { name: "Kobo" }));
    await waitFor(() => expect(t.asked()).toEqual({ level: "error", area: "import,kobo", limit: "300" }));
    await t.user.click(screen.getByRole("button", { name: "Uploads" })); // a second click takes it out
    await waitFor(() => expect(t.asked()).toEqual({ level: "error", area: "kobo", limit: "300" }));
    await t.user.click(screen.getByRole("button", { name: "All areas" }));
    await waitFor(() => expect(t.address()).toBe("?level=error"));
    await t.user.click(within(screen.getByRole("group", { name: "Show" })).getByRole("button", { name: "Everything" }));
    await waitFor(() => expect(t.address()).toBe(""));
  });

  it("search as typed, and a book filter can be taken off", async () => {
    const t = setup("/settings/activity?book=7");
    await screen.findByText("Could not read the file");
    expect(t.asked()).toEqual({ level: "info", bookId: "7", limit: "300" });
    await t.user.type(screen.getByRole("searchbox", { name: "Search the log" }), "IMP-110");
    await waitFor(() => expect(t.asked()).toEqual({ level: "info", bookId: "7", q: "IMP-110", limit: "300" }));
    await t.user.click(screen.getByTitle("Show all books"));
    await waitFor(() => expect(t.asked()).toEqual({ level: "info", q: "IMP-110", limit: "300" }));
  });
});

describe("a log line", () => {
  it("is copied with its time, level, message, code, book and details", async () => {
    const t = setup();
    vi.stubGlobal("isSecureContext", true); // https or localhost, where the clipboard is there
    const write = vi.spyOn(navigator.clipboard, "writeText");
    await t.user.click(await screen.findByText("Could not read the file"));
    await t.user.click(screen.getByRole("button", { name: "Copy this line" }));
    expect(await screen.findByRole("button", { name: "Copied" })).toBeInTheDocument();
    expect(write.mock.calls).toEqual([['2026-12-18T17:40:05Z ERROR Could not read the file [IMP-110 book=7 file="tide.epub"]']]);
    expect(await navigator.clipboard.readText()).toContain("Could not read the file");
  });
});
