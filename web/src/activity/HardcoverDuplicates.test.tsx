// Settings > Activity lists the same book under two Hardcover records, with
// links to both and "Check again"; a merged book drops out, an unmerged one
// says so, a failed check says why. Nothing shows when there are none.
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { HardcoverDuplicates } from "./HardcoverDuplicates";
import { LogPage } from "./LogPage";
import type { Job } from "../api/client";
import type { HardcoverDuplicate } from "../api/hcsync";
import { upsertJob } from "../api/events";
import { apiError, json, noAnswer, sent, serve, type Req } from "../test/http";
import { job } from "../test/data";
import { renderAt } from "../test/render";

const hc = (id: number, p: Partial<HardcoverDuplicate["linked"]> = {}): HardcoverDuplicate["linked"] => ({
  id, title: "The Lighthouse Keeper", authors: ["Ada Example"], url: `https://hardcover.app/books/keeper-${id}`, libraryBookIds: [], ...p,
});
const DUPE: HardcoverDuplicate = { bookId: 7, title: "The Lighthouse Keeper", linked: hc(600, { libraryBookIds: [7] }), shelved: hc(500) };

function setup(o: { items?: HardcoverDuplicate[]; check?: (r: Req) => Response } = {}) {
  let items = o.items ?? [DUPE];
  const jobs: Job[] = [];
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "GET /api/hardcover/duplicates":
        return json({ items });
      case "GET /api/jobs":
        return json({ items: jobs });
      case "GET /api/jobs/tasks":
        return json({ items: [] });
      case "POST /api/hardcover/duplicates/7/check": {
        if (o.check) return o.check(r);
        const j = job({ id: 90, kind: "hardcover.recheck", status: "queued" });
        jobs.unshift(j);
        return json(j, 202);
      }
    }
    return noAnswer(r);
  });
  const view = renderAt(<HardcoverDuplicates />);
  return { ...view, setItems: (x: HardcoverDuplicate[]) => (items = x) };
}

describe("Hardcover duplicates in Activity", () => {
  it("shows the library book and both Hardcover records as links", async () => {
    setup();
    const row = (await screen.findByText("The Lighthouse Keeper", { selector: "b" })).closest(".hc-dupe") as HTMLElement;
    expect(within(row).getByRole("link", { name: "The Lighthouse Keeper" })).toHaveAttribute("href", "/books/7");
    const links = within(row).getAllByRole("link", { name: /Ada Example/ });
    expect(links.map((a) => a.getAttribute("href"))).toEqual([
      "https://hardcover.app/books/keeper-600",
      "https://hardcover.app/books/keeper-500",
    ]);
    expect(within(row).getByText("Linked to")).toBeInTheDocument();
    expect(within(row).getByText("On your shelves")).toBeInTheDocument();
    expect(within(row).getByText("Hardcover #600")).toBeInTheDocument();
  });

  it("shows nothing when there are no duplicates", async () => {
    const { container } = setup({ items: [] });
    await waitFor(() => expect(sent("GET", "/api/hardcover/duplicates")).toHaveLength(1));
    expect(container.querySelector(".hc-dupes")).toBeNull();
  });

  it("Check again: waits for the job, then a merged book drops out", async () => {
    const { qc, setItems } = setup();
    await userEvent.click(await screen.findByRole("button", { name: "Check again" }));
    expect(sent("POST", "/api/hardcover/duplicates/7/check")).toHaveLength(1);
    expect(await screen.findByRole("button", { name: "Checking…" })).toBeDisabled();
    setItems([]);
    act(() => upsertJob(qc, job({ id: 90, kind: "hardcover.recheck", status: "done", result: { duplicate: false, hardcoverBookId: 500 } })));
    await waitFor(() => expect(screen.queryByText("The Lighthouse Keeper")).toBeNull());
  });

  it("Check again: says so when the records are still two", async () => {
    const { qc } = setup();
    await userEvent.click(await screen.findByRole("button", { name: "Check again" }));
    await screen.findByRole("button", { name: "Checking…" });
    act(() => upsertJob(qc, job({ id: 90, kind: "hardcover.recheck", status: "done", result: { duplicate: true, hardcoverBookId: 600 } })));
    expect(await screen.findByText("Still two records on Hardcover.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Check again" })).toBeEnabled();
  });

  it("Check again: a refused or failed check says why", async () => {
    setup({ check: () => apiError(409, "no Hardcover token is set") });
    await userEvent.click(await screen.findByRole("button", { name: "Check again" }));
    expect(await screen.findByText(/Could not check: no Hardcover token is set/)).toBeInTheDocument();
  });

  it("a failed job shows its error", async () => {
    const { qc } = setup();
    await userEvent.click(await screen.findByRole("button", { name: "Check again" }));
    await screen.findByRole("button", { name: "Checking…" });
    act(() => upsertJob(qc, job({ id: 90, kind: "hardcover.recheck", status: "failed", error: "Hardcover is down" })));
    expect(await screen.findByText("The check failed: Hardcover is down")).toBeInTheDocument();
  });

  it("is part of the Activity page", async () => {
    serve({
      "GET /api/hardcover/duplicates": { items: [DUPE] },
      "GET /api/jobs": { items: [] },
      "GET /api/jobs/tasks": { items: [] },
      "GET /api/logs": { items: [] },
      "GET /api/logs/settings": { level: "info", keepDays: 30, forcedDebug: false },
    });
    renderAt(<LogPage />);
    expect(await screen.findByRole("heading", { name: /Hardcover duplicates/ })).toBeInTheDocument();
  });
});
