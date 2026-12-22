// Editing a book by hand: only what was changed is sent, a reset is sent as
// one, nothing typed is lost by accident, and a cover is picked through a job
// whose failure is told. What an edit means is the server's business.
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { Job } from "../api/client";
import type { BookCoverOption, BookDetails } from "../api/details";
import { upsertJob } from "../api/events";
import { useJobs } from "../api/hooks";
import { apiError, json, sent, serve, write, writes, type Answer, type Req } from "../test/http";
import { fullBook, job } from "../test/data";
import { renderAt } from "../test/render";
import { EditBook } from "./EditBook";

const details = (p: Partial<BookDetails> = {}): BookDetails => ({
  values: {
    title: "Quiet Harbour",
    authors: ["Ada Example"],
    series: { name: "Harbour Saga", index: 2 },
    description: "<p>A made-up <i>text</i>.</p>",
    pageCount: 300,
    language: "en",
  },
  automatic: {
    title: "The Quiet Harbour",
    authors: ["Ada Example"],
    series: { name: "Harbour Saga", index: 2 },
    description: "<p>A made-up <i>text</i>.</p>",
    pageCount: 300,
    language: "en",
  },
  edited: ["title"],
  ...p,
});

const cover = (p: Partial<BookCoverOption>): BookCoverOption => ({ source: "hardcover", url: "https://assets.hardcover.app/a.jpg", main: false, current: false, ...p });
const COVERS = [
  cover({ source: "file", url: "/api/books/7/cover?size=file" }),
  cover({ main: true, current: true, width: 400, height: 600 }),
  cover({ url: "https://assets.hardcover.app/b.jpg", format: "Paperback", year: "1979", language: "German", publisher: "Heyne" }),
];

/** The app's job tray keeps the jobs loaded; here this does. */
function Page() {
  useJobs();
  return <EditBook b={fullBook({ id: 7, title: "Quiet Harbour" })} />;
}

function setup(o: { details?: BookDetails; patch?: (r: Req) => Answer; covers?: () => Answer; put?: (r: Req) => Answer } = {}) {
  serve({
    "GET /api/jobs": { items: [] },
    "GET /api/books/7/details": o.details ?? details(),
    "PATCH /api/books/7/details": o.patch ?? (() => json(details())),
    "GET /api/authors": { items: [{ id: 1, name: "Ada Example", bookCount: 1, covers: [] }], total: 1 },
    "GET /api/series": { items: [], total: 0 },
    "GET /api/library/languages": { items: [{ language: "en-GB", bookCount: 3 }] },
    "GET /api/books/7/covers": o.covers ?? (() => json({ choice: "automatic", linked: true, items: COVERS })),
    "PUT /api/books/7/covers": o.put ?? (() => json(job({ id: 50, kind: "hardcover.cover", status: "queued" }), 202)),
  });
  return { user: userEvent.setup(), ...renderAt(<Page />) };
}

const open = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.click(screen.getByRole("button", { name: "Edit details" }));
  return screen.findByRole("textbox", { name: "Title" });
};
const save = () => screen.getByRole("button", { name: "Save" });

describe("editing details", () => {
  it("sends only what was changed, then closes", async () => {
    const { user } = setup();
    await open(user);
    expect(save()).toBeDisabled();
    await user.type(screen.getByRole("textbox", { name: "Subtitle" }), "A Novel");
    await user.click(screen.getByRole("button", { name: "Add author" }));
    await user.type(screen.getByRole("combobox", { name: "Author 2" }), "Ben Sample");
    await user.click(screen.getByRole("button", { name: "Add author" })); // left empty
    await user.clear(screen.getByRole("spinbutton", { name: "Number in the series" }));
    await user.type(screen.getByRole("spinbutton", { name: "Number in the series" }), "2.5");
    await user.clear(screen.getByRole("spinbutton", { name: "Pages" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Language" }), "German");
    await user.click(save());
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(writes()).toEqual([
      write("PATCH", "/api/books/7/details", {
        set: { subtitle: "A Novel", authors: ["Ada Example", "Ben Sample"], series: { name: "Harbour Saga", index: 2.5 }, pageCount: 0, language: "de" },
        reset: [],
      }),
    ]);
  });

  it("takes the book out of its series when the name is emptied", async () => {
    const { user } = setup();
    await open(user);
    await user.clear(screen.getByRole("combobox", { name: "Series name" }));
    await user.click(save());
    await waitFor(() => expect(writes()).toEqual([write("PATCH", "/api/books/7/details", { set: { series: { name: "" } }, reset: [] })]));
  });

  it("marks what is set by hand and resets it to the automatic value", async () => {
    const { user } = setup();
    const title = await open(user);
    expect(screen.getAllByRole("button", { name: /^Reset / })).toHaveLength(1);
    await user.click(screen.getByRole("button", { name: "Reset title" }));
    expect(title).toHaveValue("The Quiet Harbour");
    // A field changed just now goes back without telling the server.
    await user.type(screen.getByRole("textbox", { name: "Publisher" }), "X");
    await user.click(screen.getByRole("button", { name: "Reset publisher" }));
    expect(screen.queryByRole("button", { name: /^Reset / })).not.toBeInTheDocument();
    await user.click(save());
    await waitFor(() => expect(writes()).toEqual([write("PATCH", "/api/books/7/details", { set: {}, reset: ["title"] })]));
  });

  it("keeps the description's formatting and sends it only when edited", async () => {
    const { user } = setup();
    await open(user);
    const text = screen.getByRole("textbox", { name: "Description" });
    expect(text.querySelector("i")).toHaveTextContent("text");
    text.innerHTML = "<p>Mine, <b>bold</b>.</p>";
    fireEvent.input(text);
    await user.click(save());
    await waitFor(() => expect(writes()).toEqual([write("PATCH", "/api/books/7/details", { set: { description: "<p>Mine, <b>bold</b>.</p>" }, reset: [] })]));
  });

  it("stays open with the text and the reason when the server refuses", async () => {
    const { user } = setup({ patch: () => apiError(400, 'not saved: "soon" is not a date like 1968, 1968-11 or 1968-11-05') });
    await open(user);
    await user.type(screen.getByRole("textbox", { name: "Published" }), "soon");
    await user.click(save());
    expect(await screen.findByRole("alert")).toHaveTextContent('Not saved: "soon" is not a date like 1968');
    expect(screen.getByRole("textbox", { name: "Published" })).toHaveValue("soon");
  });

  it("asks before Escape throws away what was typed", async () => {
    const { user } = setup();
    const title = await open(user);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(); // nothing typed: closes
    await open(user);
    await user.type(screen.getByRole("textbox", { name: "Subtitle" }), "A Novel");
    await user.keyboard("{Escape}");
    expect(screen.getByRole("alert")).toHaveTextContent("not saved yet");
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(screen.getByRole("textbox", { name: "Subtitle" })).toHaveValue("A Novel");
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Discard" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(title).not.toBeInTheDocument();
    expect(writes()).toEqual([]);
  });

  it("keeps the form while the covers are looked at", async () => {
    const { user } = setup();
    await open(user);
    await user.type(screen.getByRole("textbox", { name: "Subtitle" }), "A Novel");
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: /Change cover/ }));
    await user.click(await screen.findByRole("button", { name: "Back to the details" }));
    expect(screen.getByRole("textbox", { name: "Subtitle" })).toHaveValue("A Novel");
    expect(sent("GET", "/api/books/7/details")).toHaveLength(1);
  });

  it("says when the details cannot be loaded, and tries again", async () => {
    let ok = false;
    const { user } = setup();
    serve({
      "GET /api/jobs": { items: [] },
      "GET /api/authors": { items: [], total: 0 },
      "GET /api/series": { items: [], total: 0 },
      "GET /api/library/languages": { items: [] },
      "GET /api/books/7/details": () => (ok ? json(details()) : apiError(500, "database is locked")),
    });
    await user.click(screen.getByRole("button", { name: "Edit details" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The details could not be loaded: database is locked.");
    ok = true;
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("textbox", { name: "Title" })).toHaveValue("Quiet Harbour");
  });
});

describe("choosing a cover", () => {
  const finish = (client: Parameters<typeof upsertJob>[0], p: Partial<Job>) =>
    upsertJob(client, job({ id: 50, kind: "hardcover.cover", progress: 1, finishedAt: "2026-12-22T10:00:00Z", ...p }));

  it("lists the covers with their editions and marks the one shown", async () => {
    const { user } = setup();
    await user.click(screen.getByRole("button", { name: "Change cover" }));
    const shown = await screen.findByRole("button", { name: /Hardcover’s main cover/ });
    expect(shown).toHaveAttribute("aria-pressed", "true");
    expect(shown).toHaveTextContent("Shown now");
    expect(shown).toHaveTextContent("400 × 600");
    expect(screen.getByRole("button", { name: /From the book file/ })).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByRole("button", { name: /Paperback · 1979/ })).toHaveTextContent("German · Heyne");
    expect(screen.queryByRole("button", { name: /automatic cover/ })).not.toBeInTheDocument();
  });

  it("picks one, waits for the job and marks it", async () => {
    let done = false;
    const { user, qc } = setup({
      covers: () =>
        json({ choice: done ? "hardcover" : "automatic", linked: true, items: done ? COVERS.map((c) => ({ ...c, current: c.format === "Paperback" })) : COVERS }),
    });
    await user.click(screen.getByRole("button", { name: "Change cover" }));
    await user.click(await screen.findByRole("button", { name: /Paperback/ }));
    expect(writes()).toEqual([write("PUT", "/api/books/7/covers", { source: "hardcover", imageUrl: "https://assets.hardcover.app/b.jpg" })]);
    expect(screen.getByRole("button", { name: /Paperback/ })).toHaveTextContent("Getting it…");
    expect(screen.getByRole("button", { name: /From the book file/ })).toBeDisabled();
    await waitFor(() => expect(qc.getQueryData<{ items: Job[] }>(["jobs"])?.items).toHaveLength(1));
    done = true;
    finish(qc, { status: "done" });
    await waitFor(() => expect(screen.getByRole("button", { name: /Paperback/ })).toHaveTextContent("Shown now"));
    expect(screen.getByRole("button", { name: /From the book file/ })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Back to the automatic cover" }));
    expect(writes()[1]).toEqual(write("PUT", "/api/books/7/covers", { source: "automatic" }));
  });

  it("tells when the picture could not be fetched, and can pick again", async () => {
    const { user, qc } = setup();
    await user.click(screen.getByRole("button", { name: "Change cover" }));
    await user.click(await screen.findByRole("button", { name: /Paperback/ }));
    await waitFor(() => expect(qc.getQueryData<{ items: Job[] }>(["jobs"])?.items).toHaveLength(1));
    finish(qc, { status: "failed", error: "cover: 404 Not Found" });
    expect(await screen.findByRole("alert")).toHaveTextContent("The cover was not changed: cover: 404 Not Found.");
    await waitFor(() => expect(screen.getByRole("button", { name: /From the book file/ })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: /From the book file/ }));
    expect(writes()[1]).toEqual(write("PUT", "/api/books/7/covers", { source: "file" }));
  });

  it("says why the server did not take the choice, and can pick again", async () => {
    const { user } = setup({ put: () => apiError(409, "a cover is already being fetched for this book") });
    await user.click(screen.getByRole("button", { name: "Change cover" }));
    await user.click(await screen.findByRole("button", { name: /Paperback/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/a cover is already being fetched for this book/i);
    expect(screen.getByRole("button", { name: /Paperback/ })).not.toHaveTextContent("Getting it…");
    expect(screen.getByRole("button", { name: /From the book file/ })).toBeEnabled();
  });

  it("explains a book without a Hardcover link", async () => {
    const { user } = setup({ covers: () => json({ choice: "automatic", linked: false, items: [COVERS[0]] }) });
    await user.click(screen.getByRole("button", { name: "Change cover" }));
    expect(await screen.findByText(/not linked to Hardcover/)).toBeInTheDocument();
  });

  it.each([
    [409, "no Hardcover token is set", /need your Hardcover token/],
    [502, "hardcover: rate limited", /could not be loaded: hardcover: rate limited/],
  ])("says why there are no covers (%i)", async (status, error, text) => {
    const { user } = setup({ covers: () => apiError(status, error) });
    await user.click(screen.getByRole("button", { name: "Change cover" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(text);
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });
});
