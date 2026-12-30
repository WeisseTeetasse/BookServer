// The Kobo settings page: its buttons, and the minutes until an opened book counts as being read.
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { KoboPage } from "./KoboPage";
import type { KoboDevice, KoboSettings, KoboWebHighlights } from "../api/kobo";
import { keys } from "../api/keys";
import { deferred, json, noAnswer, sent, serve, write, writes } from "../test/http";
import { renderAt } from "../test/render";

const noWebHighlights: KoboWebHighlights = { waiting: 0, sent: 0, onKobo: 0, failed: 0, books: [] };

function setup(first: Partial<KoboSettings> = {}, webHighlights = noWebHighlights) {
  let settings: KoboSettings = { proxyStore: true, highlights: true, readingMinutes: 5, rereadMinutes: 30, ...first };
  serve((r) => {
    if (r.method === "GET" && r.path === "/api/kobo")
      return json({ settings, devices: [], setupSteps: [], kepub: { books: 0, ready: 0, pending: 0, failed: [] }, webHighlights });
    if (r.method === "GET" && r.path === "/api/kobo/activity") return json({ devices: [], recentBooks: [], log: [] });
    if (r.method === "PUT" && r.path === "/api/kobo/settings") return json((settings = r.body as KoboSettings));
    return noAnswer(r);
  });
  renderAt(<KoboPage />, { url: "/settings/kobo", path: "/settings/kobo" });
  return userEvent.setup();
}

const reading = () => screen.findByRole("spinbutton", { name: /becomes Reading after/ });
const again = () => screen.findByRole("spinbutton", { name: /rereading after/ });

describe("minutes until a look is reading", () => {
  it("shows them and saves a new number with Enter, keeping the other settings", async () => {
    const user = setup();
    await waitFor(async () => expect(await reading()).toHaveValue(5));
    expect(await again()).toHaveValue(30);
    await user.clear(await again());
    await user.type(await again(), "45{Enter}");
    await waitFor(() =>
      expect(writes()).toEqual([
        write("PUT", "/api/kobo/settings", { proxyStore: true, highlights: true, readingMinutes: 5, rereadMinutes: 45 }),
      ]),
    );
    expect(await again()).toHaveValue(45);
  });

  it.each(["", "0", "241", "2.5"])("%j is not saved; the old number comes back", async (typed) => {
    setup();
    await waitFor(async () => expect(await reading()).toHaveValue(5));
    const field = await reading();
    fireEvent.change(field, { target: { value: typed } });
    fireEvent.blur(field);
    expect(field).toHaveValue(5);
    expect(writes()).toEqual([]);
  });
});

describe("two quick changes", () => {
  it("are saved one after the other, and a live update in between does not bring the old settings back", async () => {
    const all: KoboSettings = { proxyStore: true, highlights: true, readingMinutes: 5, rereadMinutes: 30 };
    let settings = all;
    const first = deferred<void>();
    serve((r) => {
      if (r.method === "GET" && r.path === "/api/kobo")
        return json({ settings, devices: [], setupSteps: [], kepub: { books: 0, ready: 0, pending: 0, failed: [] }, webHighlights: noWebHighlights });
      if (r.method === "GET" && r.path === "/api/kobo/activity") return json({ devices: [], recentBooks: [], log: [] });
      if (r.method !== "PUT" || r.path !== "/api/kobo/settings") return noAnswer(r);
      const save = () => json((settings = r.body as KoboSettings));
      return writes().length === 1 ? first.promise.then(save) : save();
    });
    const { qc } = renderAt(<KoboPage />, { url: "/settings/kobo", path: "/settings/kobo" });
    const store = () => screen.getByRole("checkbox", { name: /Keep the Kobo store working/ });
    const highlights = () => screen.getByRole("checkbox", { name: /Collect highlights/ });
    await waitFor(() => expect(store()).toBeEnabled());

    await userEvent.click(store());
    const asked = sent("GET", "/api/kobo").length;
    await act(() => qc.invalidateQueries({ queryKey: keys.kobo })); // a KEPUB was converted
    expect(sent("GET", "/api/kobo").length).toBeGreaterThan(asked);
    expect(store()).not.toBeChecked();
    await userEvent.click(highlights());
    expect(writes()).toHaveLength(1);

    first.resolve();
    await waitFor(() => expect(settings).toEqual({ ...all, proxyStore: false, highlights: false }));
    await waitFor(() => expect(qc.isMutating() + qc.isFetching()).toBe(0));
    expect(writes()).toEqual([
      write("PUT", "/api/kobo/settings", { ...all, proxyStore: false }),
      write("PUT", "/api/kobo/settings", { ...all, proxyStore: false, highlights: false }),
    ]);
    expect(store()).not.toBeChecked();
    expect(highlights()).not.toBeChecked();
  });
});

describe("web reader highlights on the Kobo", () => {
  const choice = () => screen.findByRole("combobox", { name: "Send web reader highlights to the Kobo" });
  const books = [
    { bookId: 7, title: "Another Lamp", highlights: 1 },
    { bookId: 3, title: "The Lamp", highlights: 2 },
  ];
  const rest = { proxyStore: true, highlights: true, readingMinutes: 5, rereadMinutes: 30 };

  it("is off, and offers all books or one that has some", async () => {
    setup({ webHighlights: "off" }, { ...noWebHighlights, waiting: 3, books });
    expect(await choice()).toHaveDisplayValue("Off");
    expect(within(await choice()).getAllByRole("option").map((o) => o.textContent)).toEqual(["Off", "All books", "Another Lamp", "The Lamp"]);
    expect(screen.queryByText(/waiting/)).not.toBeInTheDocument();
  });

  it("saves one book, then all, then off, keeping the other settings", async () => {
    const user = setup({ webHighlights: "off" }, { ...noWebHighlights, books });
    await user.selectOptions(await choice(), "The Lamp");
    await waitFor(async () => expect(await choice()).toHaveDisplayValue("The Lamp"));
    await user.selectOptions(await choice(), "All books");
    await waitFor(async () => expect(await choice()).toHaveDisplayValue("All books"));
    await user.selectOptions(await choice(), "Off");
    await waitFor(async () => expect(await choice()).toHaveDisplayValue("Off"));
    expect(writes()).toEqual([
      write("PUT", "/api/kobo/settings", { ...rest, webHighlights: "book", webHighlightsBookId: 3 }),
      write("PUT", "/api/kobo/settings", { ...rest, webHighlights: "all" }),
      write("PUT", "/api/kobo/settings", { ...rest, webHighlights: "off" }),
    ]);
  });

  it("says how far they are and what went wrong", async () => {
    setup({ webHighlights: "all" }, { waiting: 2, sent: 1, onKobo: 4, failed: 1, problem: "Kobo's cloud turned it down (answer 400)", books });
    expect(await screen.findByText("2 waiting for the next sync · 1 sent · 4 on the Kobo")).toBeInTheDocument();
    expect(screen.getByText("1 could not be sent: Kobo's cloud turned it down (answer 400).")).toBeInTheDocument();
  });

  it("says that it turned itself off, and why", async () => {
    setup({ webHighlights: "off" }, { ...noWebHighlights, stopped: "Kobo's cloud lost 1 other highlight(s)." });
    expect(await screen.findByText("Turned off by itself. Kobo's cloud lost 1 other highlight(s).")).toBeInTheDocument();
  });

  it.each([{ proxyStore: false }, { highlights: false }])("cannot be turned on with %j, only off", async (missing) => {
    setup({ webHighlights: "off", ...missing });
    expect(await choice()).toBeDisabled();
    expect(screen.getByText(/This needs “Keep the Kobo store working”/)).toBeInTheDocument();
    cleanup();
    setup({ webHighlights: "all", ...missing });
    expect(await choice()).toBeEnabled();
  });

  it("still shows a chosen book whose highlights are gone", async () => {
    setup({ webHighlights: "book", webHighlightsBookId: 9 }, { ...noWebHighlights, books });
    expect(await choice()).toHaveDisplayValue("A book without web highlights");
  });
});

const libra: KoboDevice = {
  id: 7,
  name: "Libra",
  apiEndpoints: ["http://bookhost:8200/kobo/abc"],
  bookCount: 3,
  createdAt: "2026-12-01T10:00:00Z",
};

/** The page with these Kobos; the server does what the buttons ask. */
function withDevices(...first: KoboDevice[]) {
  let devices = first;
  serve((r) => {
    if (r.method === "GET" && r.path === "/api/kobo")
      return json({
        settings: { proxyStore: true, highlights: true, readingMinutes: 5, rereadMinutes: 30 },
        devices,
        setupSteps: [],
        kepub: { books: 0, ready: 0, pending: 0, failed: [] },
        webHighlights: noWebHighlights,
      });
    if (r.method === "GET" && r.path === "/api/kobo/activity") return json({ devices: [], recentBooks: [], log: [] });
    if (r.method === "POST" && r.path === "/api/kobo/devices") {
      const d = { ...libra, id: 8, name: (r.body as { name: string }).name, bookCount: 0 };
      devices = [...devices, d];
      return json(d, 201);
    }
    if (r.method === "POST" && r.path === "/api/kobo/devices/7/reset") return json(devices[0]);
    if (r.method === "DELETE" && r.path === "/api/kobo/devices/7") {
      devices = devices.filter((d) => d.id !== 7);
      return new Response(null, { status: 204 });
    }
    if (r.method === "POST" && r.path === "/api/highlights/import") return json({ imported: 3, skipped: 1, books: 2, unmatchedBooks: 0, sessions: 1376 });
    return noAnswer(r);
  });
  renderAt(<KoboPage />, { url: "/settings/kobo", path: "/settings/kobo" });
  return userEvent.setup();
}

const nameOfDevice = () => screen.findByRole("textbox", { name: "Name" });

describe("adding a Kobo", () => {
  it.each([
    ["  Nia's Kobo ", "Nia's Kobo"],
    ["", "Kobo"],
  ])("sends the name %j as %j, shows the new Kobo and empties the field", async (typed, name) => {
    const user = withDevices();
    await screen.findByText("No Kobo yet");
    const field = screen.getByPlaceholderText(/Name, e\.g\./);
    if (typed) await user.type(field, typed);
    await user.click(screen.getByRole("button", { name: "Add a Kobo" }));
    expect(await nameOfDevice()).toHaveValue(name);
    expect(field).toHaveValue("");
    expect(writes()).toEqual([write("POST", "/api/kobo/devices", { name })]);
  });
});

describe("the buttons of a Kobo", () => {
  it.each(["Send all books again", "Remove"])("%s asks first and does nothing on no", async (button) => {
    const ask = vi.spyOn(window, "confirm").mockReturnValue(false);
    const user = withDevices(libra);
    await user.click(await screen.findByRole("button", { name: button }));
    expect(ask).toHaveBeenCalledOnce();
    expect(ask.mock.calls[0][0]).toContain("Libra");
    expect(writes()).toEqual([]);
    expect(await nameOfDevice()).toHaveValue("Libra");
    ask.mockRestore();
  });

  it("Send all books again resets this Kobo and keeps it", async () => {
    const ask = vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = withDevices(libra);
    await user.click(await screen.findByRole("button", { name: "Send all books again" }));
    await waitFor(() => expect(writes()).toEqual([write("POST", "/api/kobo/devices/7/reset")]));
    expect(await nameOfDevice()).toHaveValue("Libra");
    ask.mockRestore();
  });

  it("Remove removes this Kobo from the page", async () => {
    const ask = vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = withDevices(libra);
    await user.click(await screen.findByRole("button", { name: "Remove" }));
    expect(await screen.findByText("No Kobo yet")).toBeInTheDocument();
    expect(writes()).toEqual([write("DELETE", "/api/kobo/devices/7")]);
    ask.mockRestore();
  });
});

describe("importing a Kobo's highlights", () => {
  it("uploads the chosen database and says what came in", async () => {
    const user = withDevices();
    const file = new File(["sqlite"], "KoboReader.sqlite");
    await user.upload(screen.getByLabelText("Import from KoboReader.sqlite"), file);
    expect(await screen.findByText(/Imported 3 from 2 books, 1 skipped/)).toBeInTheDocument();
    expect(screen.getByText(/1,376 new reading times\./)).toBeInTheDocument();
    expect(writes().map((w) => w.path)).toEqual(["/api/highlights/import"]);
    expect((writes()[0].body as { file: File }).file).toBe(file);
  });
});
