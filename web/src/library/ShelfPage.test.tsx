// One shelf's page: deleting it waits for the server (pass 4, finding 13).
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ShelfPage } from "./ShelvesPage";
import { Failures } from "../components/Failures";
import type { Shelf } from "../api/shelves";
import { page } from "../test/data";
import { apiError, deferred, json, sent, serve } from "../test/http";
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
