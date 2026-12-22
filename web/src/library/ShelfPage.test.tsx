// Shelves: one shelf's page (deleting waits for the server, pass 4 finding 13;
// editing and sorting it) and the shelves tab (dragging into a new order).
import { act, createEvent, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ShelfPage, ShelvesTab } from "./ShelvesPage";
import { Failures } from "../components/Failures";
import type { Shelf } from "../api/shelves";
import { page } from "../test/data";
import { apiError, deferred, json, noAnswer, sent, serve, write, writes } from "../test/http";
import { renderAt } from "../test/render";

const beach: Shelf = {
  id: 3, name: "Beach", kind: "manual", sort: "shelf", order: "asc", bookCount: 0, readCount: 0, covers: [],
  createdAt: "2026-12-01T10:00:00Z", updatedAt: "2026-12-01T10:00:00Z",
};

async function open(del: () => Response | Promise<Response>) {
  serve({
    "GET /api/shelves/3": beach,
    "GET /api/shelves": { items: [beach], statuses: [] },
    "GET /api/books": page([], 0),
    "GET /api/library/counts": { total: 0, status: { want: 0, reading: 0, read: 0, dnf: 0 } },
    "GET /api/hardcover/lists": { items: [] },
    "GET /api/home/hardcover-lists": { items: [] },
    "DELETE /api/shelves/3": del,
  });
  const { qc } = renderAt(<><ShelfPage /><Failures /></>, { url: "/shelves/3", path: "/shelves/:shelfId" });
  fireEvent.click(await screen.findByRole("button", { name: "Delete shelf" }));
  return Object.assign(screen.getByRole("alertdialog"), { qc });
}
const confirm = (dlg: HTMLElement) => within(dlg).getByRole("button", { name: /^Delet/ });
const deletes = () => sent("DELETE", "/api/shelves/3");

describe("deleting a shelf", () => {
  it("leaves the page only once the server deleted it, and asks once", async () => {
    const answer = deferred<Response>();
    const dlg = await open(() => answer.promise);
    fireEvent.click(confirm(dlg));
    await waitFor(() => expect(confirm(dlg)).toBeDisabled());
    fireEvent.click(confirm(dlg));
    expect(screen.queryByTestId("elsewhere")).toBeNull();
    const asked = sent("GET", "/api/shelves/3").length;
    await act(() => dlg.qc.invalidateQueries({ queryKey: ["books"] })); // the live event is here before the answer
    answer.resolve(new Response(null, { status: 204 }));
    expect(await screen.findByTestId("elsewhere")).toBeInTheDocument();
    expect(deletes()).toHaveLength(1);
    expect(sent("GET", "/api/shelves/3")).toHaveLength(asked); // not asked for again: it is gone
  });

  it.each([
    ["a server error", () => apiError(500, "disk full"), "disk full"],
    ["no answer", () => Promise.reject(new TypeError("Load failed")), "the server did not answer"],
  ])("%s: the dialog stays, says so once, and can be tried again", async (_what, fail, text) => {
    const dlg = await open(fail);
    fireEvent.click(confirm(dlg));
    expect(await within(dlg).findByRole("alert")).toHaveTextContent(`The shelf was not deleted: ${text}`);
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.queryByTestId("elsewhere")).toBeNull();
    await waitFor(() => expect(confirm(dlg)).toBeEnabled());
    fireEvent.click(confirm(dlg));
    await waitFor(() => expect(deletes()).toHaveLength(2));
  });

  it("a failure after the dialog was closed is still shown", async () => {
    const answer = deferred<Response>();
    const dlg = await open(() => answer.promise);
    fireEvent.click(confirm(dlg));
    await waitFor(() => expect(deletes()).toHaveLength(1));
    fireEvent.click(within(dlg).getByRole("button", { name: "Keep it" }));
    answer.resolve(json({ error: "disk full" }, 500));
    expect(await screen.findByRole("alert")).toHaveTextContent("The shelf was not deletedDisk full.");
  });
});

const shelf = (id: number, name: string, more: Partial<Shelf> = {}): Shelf => ({ ...beach, id, name, ...more });

/** The shelf pages with these shelves; the server keeps what is changed. */
function server(first: Shelf[], list?: () => Response | Promise<Response>) {
  let shelves = first;
  serve((r) => {
    const m = r.path.match(/^\/api\/shelves\/(\d+)$/);
    const found = shelves.find((s) => s.id === Number(m?.[1]));
    if (r.method === "GET" && r.path === "/api/shelves") return list?.() ?? json({ items: shelves, statuses: [] });
    if (r.method === "PUT" && r.path === "/api/shelves/order") {
      const ids = (r.body as { shelfIds: number[] }).shelfIds;
      shelves = ids.map((i) => shelves.find((s) => s.id === i)!);
      return json({ items: shelves, statuses: [] });
    }
    if (m && found && r.method === "GET") return json(found);
    if (m && found && r.method === "PATCH") {
      const next = { ...found, ...(r.body as Partial<Shelf>) };
      shelves = shelves.map((s) => (s.id === next.id ? next : s));
      return json(next);
    }
    if (m && found && r.method === "DELETE") {
      shelves = shelves.filter((s) => s !== found);
      return new Response(null, { status: 204 });
    }
    if (r.method === "GET" && r.path === "/api/books") return json(page([], 0));
    if (r.method === "GET" && r.path === "/api/library/counts")
      return json({ total: 0, status: { want: 0, reading: 0, read: 0, dnf: 0 } });
    if (r.method === "GET" && (r.path === "/api/hardcover/lists" || r.path === "/api/home/hardcover-lists")) return json({ items: [] });
    if (r.method === "GET" && r.path === "/api/library/languages") return json({ items: [] });
    return noAnswer(r);
  });
}

const openShelf = (id: number) => renderAt(<ShelfPage />, { url: `/shelves/${id}`, path: "/shelves/:shelfId" });

describe("changing a shelf", () => {
  it("Edit saves the new name and description and shows them", async () => {
    server([beach]);
    openShelf(3);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const dlg = screen.getByRole("dialog");
    await user.clear(within(dlg).getByLabelText("Name"));
    await user.type(within(dlg).getByLabelText("Name"), " Island ");
    await user.type(within(dlg).getByLabelText("Description"), "Sand and salt");
    await user.click(within(dlg).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByRole("heading", { name: "Island" })).toBeInTheDocument();
    expect(screen.getByText("Sand and salt")).toBeInTheDocument();
    expect(writes()).toEqual([write("PATCH", "/api/shelves/3", { name: "Island", description: "Sand and salt" })]);
  });

  it("the sort and its direction are saved on the shelf", async () => {
    server([beach]);
    openShelf(3);
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Beach" });
    await user.selectOptions(screen.getByRole("combobox"), "added");
    await waitFor(() => expect(writes()).toEqual([write("PATCH", "/api/shelves/3", { sort: "added", order: "desc" })]));
    await user.click(screen.getByRole("button", { name: "Reverse order" }));
    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[1]).toEqual(write("PATCH", "/api/shelves/3", { order: "asc" }));
  });
});

describe("the shelves tab", () => {
  const three = [shelf(1, "Attic"), shelf(2, "Boat"), shelf(3, "Cabin")];
  const names = () => screen.getAllByRole("link").map((l) => l.querySelector("b")?.textContent);

  /** Drags one shelf card and drops it on the left or right half of another. */
  function drag(from: string, onto: string, half: "left" | "right") {
    const card = (name: string) => screen.getByText(name).closest("a")!;
    const dataTransfer = { effectAllowed: "", setData() {}, setDragImage() {} };
    const target = card(onto);
    target.getBoundingClientRect = () => ({ left: 100, width: 100, top: 0 }) as DOMRect;
    const at = (type: "dragOver" | "drop") => {
      const e = createEvent[type](target, { dataTransfer });
      Object.defineProperty(e, "clientX", { value: half === "left" ? 110 : 190 });
      fireEvent(target, e);
    };
    fireEvent.dragStart(card(from), { dataTransfer });
    at("dragOver");
    at("drop");
  }

  it.each([
    ["Attic", "Cabin", "right", [2, 3, 1]],
    ["Cabin", "Boat", "left", [1, 3, 2]],
  ] as const)("dragging %s onto %s (%s half) saves the new order and shows it at once", async (from, onto, half, ids) => {
    server(three);
    renderAt(<ShelvesTab />, { url: "/library/shelves", path: "/library/shelves" });
    await screen.findByText("Attic");
    drag(from, onto, half);
    const want = ids.map((i) => three[i - 1].name);
    await waitFor(() => expect(names()).toEqual(want));
    expect(writes()).toEqual([write("PUT", "/api/shelves/order", { shelfIds: [...ids] })]);
  });

  it("a shelf dropped back on itself keeps its place and saves nothing", async () => {
    server(three);
    renderAt(<ShelvesTab />, { url: "/library/shelves", path: "/library/shelves" });
    await screen.findByText("Attic");
    drag("Boat", "Boat", "right");
    drag("Attic", "Cabin", "right"); // a later drop, so a request of the first would be here too
    await waitFor(() => expect(names()).toEqual(["Boat", "Cabin", "Attic"]));
    expect(writes()).toEqual([write("PUT", "/api/shelves/order", { shelfIds: [2, 3, 1] })]);
  });

  it("a deleted shelf is gone from the list at once, before the list is read again", async () => {
    let asked = 0;
    const later = deferred<Response>();
    server([shelf(1, "Attic"), shelf(3, "Cabin")], () => (++asked === 1 ? json({ items: [shelf(1, "Attic"), shelf(3, "Cabin")], statuses: [] }) : later.promise));
    renderAt(<ShelvesTab />, {
      url: "/library/shelves",
      path: "/library/shelves",
      routes: [{ path: "/shelves/:shelfId", element: <ShelfPage /> }],
    });
    const user = userEvent.setup();
    await user.click(await screen.findByText("Cabin"));
    await user.click(await screen.findByRole("button", { name: "Delete shelf" }));
    await user.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Delete shelf" }));
    expect(await screen.findByText("Attic")).toBeInTheDocument();
    expect(screen.queryByText("Cabin")).toBeNull();
    later.resolve(json({ items: [shelf(1, "Attic")], statuses: [] }));
  });
});
