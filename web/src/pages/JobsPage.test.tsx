// Settings > Jobs: what the workers are doing now (one row per running run,
// with the book it is on), and task rows that show the running run even when
// newer runs of the same task are waiting.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { JobsPage } from "./JobsPage";
import type { Job, JobTask } from "../api/client";
import { keys } from "../api/keys";
import { patchJobTasks } from "../api/events";
import { json, serve } from "../test/http";
import { job } from "../test/data";
import { renderAt } from "../test/render";

const task = (p: Partial<JobTask>): JobTask => ({ key: "x", kind: "x", title: "X", recurring: false, runs: 0, failedRuns: 0, recent: [], running: 0, waiting: 0, ...p });

function setup(running: Job[], tasks: JobTask[]) {
  const server: { running: Job[]; tasks: JobTask[]; cancelAnswer?: Job } = { running, tasks };
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "GET /api/jobs":
        expect(r.url.searchParams.get("status")).toBe("running");
        return json({ items: server.running });
      case "GET /api/jobs/tasks":
        return json({ items: server.tasks });
      case "POST /api/jobs/12/cancel":
        return json(server.cancelAnswer ?? { ...m2, status: "canceled" });
    }
    return json({ error: "unexpected" }, 599);
  });
  return { ...renderAt(<JobsPage />), server };
}

const m1 = job({ id: 11, kind: "hardcover.match", title: "Match 34 books on Hardcover", progress: 0.65, message: "23 of 34: Livesuit" });
const m2 = job({ id: 12, kind: "hardcover.match", title: "Match 30 books on Hardcover", progress: 0.1, message: "3 of 30: Dune" });
const tasks = [
  task({ key: "hardcover.match", kind: "hardcover.match", title: "Match books on Hardcover", running: 2, waiting: 3, active: m1 }),
  task({ key: "kepubify", kind: "kepubify", title: "KEPUB conversion", waiting: 2, active: job({ id: 13, kind: "kepubify", status: "queued", title: "Converting 7 books for Kobo" }) }),
];

describe("Jobs page", () => {
  it("shows what each worker is doing, with the book and progress", async () => {
    setup([m2, m1], tasks);
    const now = await screen.findByRole("region", { name: "Running now" });
    expect(within(now).getByText(/2 workers busy · 5 waiting/)).toBeInTheDocument();
    const names = within(now).getAllByText(/Match \d+ books on Hardcover/).map((e) => e.textContent);
    expect(names).toEqual(["Match 34 books on Hardcover", "Match 30 books on Hardcover"]); // oldest first, stable
    expect(within(now).getByText("23 of 34: Livesuit")).toBeInTheDocument();
    expect(within(now).getByText("65 %")).toBeInTheDocument();
  });

  it("says when nothing is running", async () => {
    setup([], [task({ key: "kepubify", title: "KEPUB conversion" })]);
    const now = await screen.findByRole("region", { name: "Running now" });
    expect(within(now).getByText("Nothing is running")).toBeInTheDocument();
  });

  it("task rows show the running run and how many wait, not the newest waiting one", async () => {
    setup([m1, m2], tasks);
    expect(await screen.findByText("2 running · 3 waiting")).toBeInTheDocument();
    expect(screen.getByText(/23 of 34: Livesuit \(and 1 more\)/)).toBeInTheDocument();
    expect(screen.getByText("2 waiting for a free worker")).toBeInTheDocument();
  });

  it("patches progress of a running run in place", async () => {
    const { qc } = setup([m1, m2], tasks);
    await screen.findByText("23 of 34: Livesuit (and 1 more)", { exact: false });
    await screen.findByText("3 of 30: Dune");
    patchJobTasks(qc, { ...m2, progress: 0.2, message: "6 of 30: Emma" });
    expect(qc.getQueryData<Job[]>(keys.runningJobs)?.find((j) => j.id === 12)?.message).toBe("6 of 30: Emma");
    expect(await screen.findByText("6 of 30: Emma")).toBeInTheDocument();
  });

  it("updates the waiting count and the running rows live as runs finish and start", async () => {
    const { qc, server } = setup([m1, m2], tasks);
    const now = await screen.findByRole("region", { name: "Running now" });
    expect(within(now).getByText(/2 workers busy · 5 waiting/)).toBeInTheDocument();
    expect(screen.getByText("2 running · 3 waiting")).toBeInTheDocument();

    // m1 finishes and a waiting match run starts: the server has the new state,
    // the `job` events arrive, and the page refetches (at most once a second).
    const m3 = job({ id: 14, kind: "hardcover.match", title: "Match 28 books on Hardcover", progress: 0, message: "1 of 28: Emma" });
    server.running = [m2, m3];
    server.tasks = [{ ...tasks[0], waiting: 2, active: m2 }, { ...tasks[1], waiting: 1 }];
    patchJobTasks(qc, { ...m1, status: "done", progress: 1 });
    patchJobTasks(qc, m3);

    expect(await within(now).findByText(/2 workers busy · 3 waiting/, {}, { timeout: 2500 })).toBeInTheDocument();
    expect(screen.getByText("2 running · 2 waiting")).toBeInTheDocument();
    expect(screen.getByText("1 waiting for a free worker")).toBeInTheDocument();
    expect(within(now).getByText("1 of 28: Emma")).toBeInTheDocument();
    expect(within(now).queryByText("23 of 34: Livesuit")).toBeNull();
  });

  it("cancelling says so in place, never flips back to running, and the row goes when it stopped", async () => {
    const { qc, server } = setup([m1, m2], tasks);
    const now = await screen.findByRole("region", { name: "Running now" });
    await within(now).findByText("3 of 30: Dune");
    server.cancelAnswer = m2; // still stopping when the server answers
    const row = within(now).getByText("Match 30 books on Hardcover").closest(".worker") as HTMLElement;
    await userEvent.click(within(row).getByRole("button", { name: "Cancel" }));
    expect(await within(now).findByText("Cancelling…")).toBeInTheDocument();
    expect(within(now).queryByText("3 of 30: Dune")).toBeNull();

    // A late progress event from the stopping run, then its end.
    server.running = [m1];
    patchJobTasks(qc, { ...m2, status: "canceled" });
    expect(qc.getQueryData<Job[]>(keys.runningJobs)?.map((j) => j.id)).toEqual([11]);
    await waitFor(() => expect(within(now).queryByText("Match 30 books on Hardcover")).toBeNull());
  });
});
