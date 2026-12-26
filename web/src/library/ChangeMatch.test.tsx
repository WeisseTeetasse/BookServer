// Change match on the book page: the book linked now is shown with how it
// stands on Hardcover, it is not offered again, a candidate or search result
// (a pasted hardcover.app link too) is picked, and the switch is sent with
// the choice about the old shelf entry; the answer says what was taken back.
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ChangeMatch } from "./ChangeMatch";
import type { HardcoverBook, HardcoverMatch } from "../api/review";
import { json, noAnswer, sent, serve, writes } from "../test/http";
import { fullBook } from "../test/data";
import { renderAt } from "../test/render";

const hc = (id: number, title: string, p: Partial<HardcoverBook> = {}): HardcoverBook => ({ id, title, authors: ["Echoes"], libraryBookIds: [], ...p });
const WRONG = hc(2817720, "STAR TREK - VOY - 15", { libraryBookIds: [437] });
const RIGHT = hc(1596802, "Echoes", { authors: ["Dean Wesley Smith"], releaseYear: 1998 });

function setup(linked: HardcoverMatch["linked"], answer: Partial<HardcoverMatch> = {}) {
  const b = fullBook({ id: 437, title: "Echoes", hardcoverId: 2817720 });
  serve((r) => {
    if (r.method === "GET" && r.path === "/api/hardcover/matches/437")
      return json({ bookId: 437, state: "confirmed", hardcoverBookId: 2817720, score: 1, method: "manual", candidates: [{ book: WRONG, score: 0.36, reasons: [], byIsbn: false }], updatedAt: "2026-12-26T21:17:44Z", linked });
    if (r.method === "GET" && r.path === "/api/hardcover/search") return json({ items: [RIGHT, WRONG] });
    if (r.method === "PUT" && r.path === "/api/hardcover/matches/437")
      return json({ bookId: 437, state: "confirmed", hardcoverBookId: 1596802, score: 1, method: "manual", candidates: [], updatedAt: "2026-12-26T21:21:12Z", ...answer });
    return noAnswer(r);
  });
  const user = userEvent.setup();
  renderAt(<ChangeMatch b={b} />);
  return { user };
}

describe("Change match", () => {
  it("switches to a book found by a pasted link and takes the old one off the shelf", async () => {
    const { user } = setup({ book: WRONG, shelfStatus: "want", upNext: true }, { restored: ["status", "rating"], removingOld: true });
    await user.click(screen.getByRole("button", { name: /Change match/ }));
    const dlg = await screen.findByRole("dialog", { name: "Change match" });
    expect(await within(dlg).findByText("On your Hardcover shelf as Want to read and on Up next.")).toBeTruthy();
    // The book linked now is not offered as a candidate.
    expect(within(dlg).queryByRole("radiogroup", { name: "Candidates" })).toBeNull();

    await user.type(within(dlg).getByPlaceholderText(/Search Hardcover/), "https://hardcover.app/books/echoes-1998");
    const results = await within(dlg).findByRole("radiogroup", { name: "Search results" });
    expect(sent("GET", "/api/hardcover/search").at(-1)?.query.get("q")).toBe("https://hardcover.app/books/echoes-1998");
    expect(within(results).getAllByRole("radio")).toHaveLength(1);
    await user.click(within(results).getByRole("radio"));
    await user.click(within(dlg).getByRole("checkbox", { name: /Also take “STAR TREK - VOY - 15” off my Hardcover shelf and Up next/ }));
    await user.click(within(dlg).getByRole("button", { name: "Switch to “Echoes”" }));

    expect(writes()).toEqual([{ method: "PUT", path: "/api/hardcover/matches/437", query: "", body: { hardcoverBookId: 1596802, removeOld: true } }]);
    const done = await screen.findByRole("dialog", { name: "Match changed" });
    expect(within(done).getByText(/The status and rating came from the old book and went back to what they were before/)).toBeTruthy();
    expect(within(done).getByText(/is being taken off your Hardcover shelf/)).toBeTruthy();
  });

  it("leaves the old shelf entry unless asked, and does not offer to remove one another book has", async () => {
    const { user } = setup({ book: { ...WRONG, libraryBookIds: [437, 12] }, shelfStatus: "read", upNext: false });
    await user.click(screen.getByRole("button", { name: /Change match/ }));
    const dlg = await screen.findByRole("dialog", { name: "Change match" });
    await user.type(within(dlg).getByPlaceholderText(/Search Hardcover/), "echoes");
    await user.click(within(await within(dlg).findByRole("radiogroup", { name: "Search results" })).getByRole("radio"));
    expect(within(dlg).queryByRole("checkbox")).toBeNull();
    expect(within(dlg).getByText(/another book in your library is matched to it/)).toBeTruthy();
    await user.click(within(dlg).getByRole("button", { name: "Switch to “Echoes”" }));
    expect(writes()).toEqual([{ method: "PUT", path: "/api/hardcover/matches/437", query: "", body: { hardcoverBookId: 1596802, removeOld: false } }]);
    expect(await screen.findByText(/stays on your Hardcover shelf as Read/)).toBeTruthy();
  });
});
