// Deleting picked books from the selection bar: asks first, then sends one
// request for all of them and stops selecting.
import { useEffect } from "react";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SelectionBar } from "./ShelvesPage";
import { useSelection } from "./selection";
import { renderAt } from "../test/render";
import { sent, serve } from "../test/http";

function Picked({ ids }: { ids: number[] }) {
  const sel = useSelection();
  useEffect(() => {
    sel.start();
    sel.set(ids, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return sel.active ? <SelectionBar sel={sel} /> : <p>not selecting</p>;
}

afterEach(() => vi.unstubAllGlobals());

describe("SelectionBar delete", () => {
  it("deletes the picked books after a yes", async () => {
    serve({ "POST /api/books/delete": { deleted: [3, 4] } });
    const ask = vi.fn((_message?: string) => true);
    vi.stubGlobal("confirm", ask);
    renderAt(<Picked ids={[3, 4]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Delete/ }));
    expect(ask.mock.calls[0][0]).toMatch(/^Delete these 2 books/);
    await screen.findByText("not selecting");
    expect(sent("POST", "/api/books/delete").map((r) => r.body)).toEqual([{ bookIds: [3, 4] }]);
  });

  it("sends nothing after a no", async () => {
    vi.stubGlobal("confirm", vi.fn(() => false));
    renderAt(<Picked ids={[3]} />);
    fireEvent.click(await screen.findByRole("button", { name: /Delete/ }));
    await waitFor(() => expect(sent("POST", "/api/books/delete")).toEqual([]));
    expect(screen.getByRole("toolbar")).toBeTruthy();
  });
});
