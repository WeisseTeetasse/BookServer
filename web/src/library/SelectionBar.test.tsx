// Deleting picked books from the selection bar: asks first, then sends one
// request for all of them and stops selecting.
import { useEffect } from "react";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SelectionBar } from "./ShelvesPage";
import { useSelection } from "./selection";
import { Failures } from "../components/Failures";
import { renderAt } from "../test/render";
import { apiError, deferred, json, sent, serve } from "../test/http";
import type { Shelf } from "../api/shelves";

function Picked({ ids, from }: { ids: number[]; from?: Shelf }) {
  const sel = useSelection();
  useEffect(() => {
    sel.start();
    sel.set(ids, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return sel.active ? <><SelectionBar sel={sel} removeFrom={from} /><Failures /></> : <p>not selecting</p>;
}

afterEach(() => vi.unstubAllGlobals());

describe("SelectionBar delete", () => {
  it("deletes the picked books after a yes", async () => {
    serve({ "POST /api/books/delete-preview": { linked: true, read: true, books: [{ id: 3, title: "Salt Road", authors: ["Ada Example", "Bo Sample"] }, { id: 4, title: "Tide", authors: [] }] }, "POST /api/books/delete": { deleted: [3, 4] } });
    renderAt(<Picked ids={[3, 4]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Delete/ }));
    expect(await screen.findByText(/yearly goal/)).toBeTruthy();
    expect(screen.getByText(/last linked copy/)).toBeTruthy();
    // Each book by name: some may be hidden by a search or filter by now.
    const named = within(screen.getByRole("list", { name: "Books to delete" })).getAllByRole("listitem");
    expect(named.map((li) => li.textContent)).toEqual(["Salt RoadAda Example, Bo Sample", "Tide"]);
    fireEvent.click(screen.getByRole("button", { name: "Delete permanently" }));
    await screen.findByText("not selecting");
    expect(sent("POST", "/api/books/delete").map((r) => r.body)).toEqual([{ bookIds: [3, 4] }]);
  });

  it("says what sets two books of the same name apart", async () => {
    const twin = { title: "Tide", authors: ["Ada Example"] };
    serve({ "POST /api/books/delete-preview": { linked: false, read: false, books: [
      { id: 3, ...twin, distinguish: { year: "2002", isbn: "9780306406157", publisher: "Gull Press", language: "de" } },
      { id: 4, ...twin, distinguish: { series: { name: "Coast Stories", index: 2 }, addedAt: "2026-12-02T11:30:00", copy: 2 } },
    ] } });
    renderAt(<Picked ids={[3, 4]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Delete/ }));
    const named = within(await screen.findByRole("list", { name: "Books to delete" })).getAllByRole("listitem");
    expect(named.map((li) => li.textContent)).toEqual([
      "TideAda Example2002 · Gull Press · ISBN 9780306406157 · German",
      "TideAda ExampleCoast Stories, book 2 · added 2 Dec 2026, 11:30 · copy 2",
    ]);
  });

  it("sends nothing after a no", async () => {
    serve({ "POST /api/books/delete-preview": { linked: false, read: false, books: [{ id: 3, title: "Salt Road", authors: [] }] } });
    renderAt(<Picked ids={[3]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Delete/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(sent("POST", "/api/books/delete")).toEqual([]));
    expect(screen.getByRole("toolbar")).toBeTruthy();
  });
});

const shelf = (p: Partial<Shelf> = {}): Shelf => ({
  id: 3,
  name: "Beach",
  kind: "manual",
  sort: "shelf",
  order: "asc",
  bookCount: 2,
  readCount: 0,
  covers: [],
  createdAt: "2026-12-01T10:00:00Z",
  updatedAt: "2026-12-01T10:00:00Z",
  ...p,
});
const shelves = { items: [shelf(), shelf({ id: 4, name: "Winter", bookCount: 0 })], statuses: [] };

describe("SelectionBar Add to shelf (BS-43)", () => {
  it("one picked book: ticks the shelves it is on, and a click on a ticked one takes it off", async () => {
    serve({
      "GET /api/shelves": shelves,
      "GET /api/books/3/shelves": { items: [{ id: 3, name: "Beach", kind: "manual" }] },
      "POST /api/shelves/3/books/remove": shelf({ bookCount: 1 }),
    });
    renderAt(<Picked ids={[3]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Add to shelf/ }));
    const beach = await screen.findByRole("menuitemcheckbox", { name: /Beach/ });
    await waitFor(() => expect(beach).toHaveAttribute("aria-checked", "true"));
    expect(screen.getByRole("menuitemcheckbox", { name: /Winter/ })).toHaveAttribute("aria-checked", "false");
    fireEvent.click(beach);
    await waitFor(() => expect(sent("POST", "/api/shelves/3/books/remove").map((r) => r.body)).toEqual([{ bookIds: [3] }]));
    expect(sent("POST", "/api/shelves/3/books")).toEqual([]);
  });

  it("one picked book: shelves can't be clicked until its own shelves are known", async () => {
    const mine = deferred<Response>();
    serve({ "GET /api/shelves": shelves, "GET /api/books/3/shelves": () => mine.promise });
    renderAt(<Picked ids={[3]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Add to shelf/ }));
    const beach = await screen.findByRole("menuitemcheckbox", { name: /Beach/ });
    expect(beach).toBeDisabled();
    mine.resolve(json({ items: [] }));
    await waitFor(() => expect(beach).toBeEnabled());
  });

  it("several books: a failure keeps the picker and the selection open and shows the error", async () => {
    serve({ "GET /api/shelves": shelves, "POST /api/shelves/4/books": () => apiError(500, "disk full") });
    renderAt(<Picked ids={[3, 4]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Add to shelf/ }));
    fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: /Winter/ }));
    expect(await screen.findByText(/disk full/)).toBeInTheDocument();
    expect(screen.getByText("Put 2 books on a shelf")).toBeInTheDocument();
    expect(screen.getByText("2 selected")).toBeInTheDocument();
    expect(sent("POST", "/api/shelves/4/books").map((r) => r.body)).toEqual([{ bookIds: [3, 4] }]);
  });

  it("several books: closes and stops selecting once they are on the shelf", async () => {
    const answer = deferred<Response>();
    serve({ "GET /api/shelves": shelves, "POST /api/shelves/4/books": () => answer.promise });
    renderAt(<Picked ids={[3, 4]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Add to shelf/ }));
    fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: /Winter/ }));
    // Still open while the request runs.
    expect(screen.getByText("Put 2 books on a shelf")).toBeInTheDocument();
    answer.resolve(json(shelf({ id: 4, name: "Winter", bookCount: 2 })));
    await screen.findByText("not selecting");
  });
});

describe("SelectionBar Take off this shelf (pass 4, finding 13)", () => {
  const path = "/api/shelves/3/books/remove";
  const off = () => screen.getByRole("button", { name: /Take off this shelf/ });

  it.each([
    ["a server error", () => apiError(500, "disk full"), "Disk full."],
    ["no answer", () => Promise.reject(new TypeError("Load failed")), "The server did not answer."],
  ])("%s: says so, keeps the books picked, and Try again takes them off", async (_what, fail, text) => {
    let broken = true;
    serve({ [`POST ${path}`]: () => (broken ? fail() : json(shelf({ bookCount: 0 }))) });
    renderAt(<Picked ids={[3, 4]} from={shelf()} />);
    await screen.findByText("2 selected");
    fireEvent.click(off());
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(`Nothing was taken off “Beach”${text}`);
    expect(screen.getByText("2 selected")).toBeInTheDocument();
    broken = false;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(sent("POST", path).map((r) => r.body)).toEqual([{ bookIds: [3, 4] }, { bookIds: [3, 4] }]));
    expect(await screen.findByText("Pick books")).toBeInTheDocument(); // none of them is picked any more
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps the pick and sends nothing twice while it runs, then unpicks", async () => {
    const answer = deferred<Response>();
    serve({ [`POST ${path}`]: () => answer.promise });
    renderAt(<Picked ids={[3, 4]} from={shelf()} />);
    await screen.findByText("2 selected");
    fireEvent.click(off());
    await waitFor(() => expect(off()).toBeDisabled());
    fireEvent.click(off());
    expect(screen.getByText("2 selected")).toBeInTheDocument();
    answer.resolve(json(shelf({ bookCount: 0 })));
    await screen.findByText("Pick books");
    expect(sent("POST", path)).toHaveLength(1);
  });
});
