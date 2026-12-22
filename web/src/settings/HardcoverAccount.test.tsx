// Settings > Hardcover sync, account panel: paste a token, the server checks
// it, the panel names the account (or says Hardcover refused it); change and
// remove it. The token is a masked field and never shown back.
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { HardcoverAccount } from "./HardcoverAccount";
import { keys } from "../api/keys";
import { json, noAnswer, sent, serve } from "../test/http";
import { job } from "../test/data";
import { renderAt } from "../test/render";

type Conn = { configured: boolean; tokenRejected: boolean; tokenHint?: string; user?: { id: number; username: string }; lastRefreshAt?: string; lastError?: string };
const counts = { lists: 0, userBooks: 0, matches: {} };

function setup(start: Conn) {
  let conn: Conn = start;
  const server = { set: (c: Conn) => (conn = c) };
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "GET /api/hardcover":
        return json({ ...conn, counts });
      case "PUT /api/hardcover/token":
        return json(job({ kind: "hc_refresh", status: "queued" }), 202);
      case "DELETE /api/hardcover/token":
        conn = { configured: false, tokenRejected: false };
        return json({ ...conn, counts });
    }
    return noAnswer(r);
  });
  const view = renderAt(<HardcoverAccount />);
  return { ...view, server };
}

describe("Hardcover account", () => {
  it("asks for a token when none is set, masked, and saves it", async () => {
    const { qc, server } = setup({ configured: false, tokenRejected: false });
    expect(await screen.findByText(/Not connected/)).toBeInTheDocument();
    const field = screen.getByLabelText("Hardcover API token");
    expect(field).toHaveAttribute("type", "password");
    const save = screen.getByRole("button", { name: "Save and check" });
    expect(save).toBeDisabled();

    await userEvent.type(field, "  Bearer abc.def.ghi1234 ");
    await userEvent.click(save);
    await waitFor(() => expect(sent("PUT", "/api/hardcover/token")).toHaveLength(1));
    expect(sent("PUT", "/api/hardcover/token")[0].body).toEqual({ token: "Bearer abc.def.ghi1234" });
    expect(await screen.findByText(/Checking the token/)).toBeInTheDocument();
    expect(screen.queryByLabelText("Hardcover API token")).toBeNull();

    // The check job finishes; the `hardcover` event refetches the status.
    server.set({ configured: true, tokenRejected: false, tokenHint: "1234", user: { id: 7, username: "reader" }, lastRefreshAt: "2026-12-18T17:40:00Z" });
    await qc.invalidateQueries({ queryKey: keys.hardcover });
    expect(await screen.findByText("reader")).toBeInTheDocument();
    expect(screen.getByText(/token ending in 1234/)).toBeInTheDocument();
    expect(screen.queryByText(/Checking/)).toBeNull();
  });

  it("says when Hardcover refused the token and offers the field again", async () => {
    const { qc, server } = setup({ configured: false, tokenRejected: false });
    await userEvent.type(await screen.findByLabelText("Hardcover API token"), "wrong");
    await userEvent.click(screen.getByRole("button", { name: "Save and check" }));
    await screen.findByText(/Checking the token/);
    server.set({ configured: true, tokenRejected: true, tokenHint: "rong" });
    await qc.invalidateQueries({ queryKey: keys.hardcover });
    expect(await screen.findByText(/Hardcover refused the token/)).toBeInTheDocument();
    expect(screen.getByLabelText("Hardcover API token")).toHaveValue("");
  });

  it("changes the token, with Cancel", async () => {
    setup({ configured: true, tokenRejected: false, tokenHint: "9f3a", user: { id: 1, username: "reader" } });
    await userEvent.click(await screen.findByRole("button", { name: "Change token" }));
    expect(screen.getByLabelText("Hardcover API token")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByLabelText("Hardcover API token")).toBeNull();
    expect(screen.getByText("reader")).toBeInTheDocument();
  });

  it("removes the token only after a second click", async () => {
    setup({ configured: true, tokenRejected: false, tokenHint: "9f3a", user: { id: 1, username: "reader" } });
    await userEvent.click(await screen.findByRole("button", { name: "Remove…" }));
    expect(sent("DELETE", "/api/hardcover/token")).toHaveLength(0);
    expect(screen.getByText(/stops all Hardcover syncing/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Remove token" }));
    await waitFor(() => expect(sent("DELETE", "/api/hardcover/token")).toHaveLength(1));
    expect(await screen.findByText(/Not connected/)).toBeInTheDocument();
    expect(screen.getByLabelText("Hardcover API token")).toBeInTheDocument();
  });

  it("does not wait for the next live message: it reads the status again and lists the check job", async () => {
    let conn: Conn = { configured: false, tokenRejected: false };
    serve((r) => {
      if (r.method === "GET" && r.path === "/api/hardcover") return json({ ...conn, counts });
      if (r.method === "PUT" && r.path === "/api/hardcover/token") {
        conn = { configured: true, tokenRejected: true, tokenHint: "rong" }; // already refused when the answer is in
        return json(job({ id: 41, kind: "hc_refresh", status: "queued" }), 202);
      }
      return noAnswer(r);
    });
    const { qc } = renderAt(<HardcoverAccount />);
    qc.setQueryData(keys.jobs, { items: [] });
    qc.setQueryData(keys.hcSyncPreview, { from: "before the token" });
    await userEvent.type(await screen.findByLabelText("Hardcover API token"), "wrong");
    await userEvent.click(screen.getByRole("button", { name: "Save and check" }));
    expect(await screen.findByText(/Hardcover refused the token/)).toBeInTheDocument();
    expect(qc.getQueryData<{ items: { id: number }[] }>(keys.jobs)?.items.map((j) => j.id)).toEqual([41]);
    expect(qc.getQueryState(keys.hcSyncPreview)?.isInvalidated).toBe(true);
  });

  it("never shows the typed token back: not while checking, not afterwards, not in the field", async () => {
    const { qc, server } = setup({ configured: false, tokenRejected: false });
    const token = "Bearer abc.def.ghi1234";
    /** Everything on the page: its text and what the fields hold. */
    const shown = () => [document.body.textContent, ...[...document.querySelectorAll("input")].map((i) => i.value)].join(" ");
    await userEvent.type(await screen.findByLabelText("Hardcover API token"), token);
    await userEvent.click(screen.getByRole("button", { name: "Save and check" }));
    await screen.findByText(/Checking the token/);
    expect(shown()).not.toContain("abc.def");
    server.set({ configured: true, tokenRejected: false, tokenHint: "1234", user: { id: 7, username: "reader" }, lastRefreshAt: "2026-12-18T17:40:00Z" });
    await qc.invalidateQueries({ queryKey: keys.hardcover });
    await screen.findByText("reader");
    expect(shown()).not.toContain("abc.def");
    await userEvent.click(screen.getByRole("button", { name: "Change token" }));
    expect(screen.getByLabelText("Hardcover API token")).toHaveValue("");
    expect(shown()).not.toContain("abc.def");
  });
});
