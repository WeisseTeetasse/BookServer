// Settings > Jobs: rows in a fixed order; a running task is shaded in place
// with what each of its runs is on (owner, 2026-12-18: rows must not move).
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

const names = () => [...document.querySelectorAll(".task-name b")].map((e) => e.textContent);
const rowOf = (title: string) => screen.getByText(title, { selector: ".task-name b" }).closest(".task") as HTMLElement;

describe("Jobs page", () => {
  it("shades running tasks in place and shows what each run is on", async () => {
    setup([m2, m1], tasks);
    expect(await screen.findByText(/2 workers busy · 5 waiting/)).toBeInTheDocument();
    const match = rowOf("Match books on Hardcover");
    expect(match).toHaveClass("busy");
    expect(within(match).getByText("23 of 34: Livesuit (and 1 more)")).toBeInTheDocument();
    expect(within(match).getByText("65 % · 2 running · 3 waiting")).toBeInTheDocument();
    expect(within(match).getByRole("progressbar", { hidden: true })).toHaveAttribute("aria-valuenow", "65");
    // Opened: every run with its step and Cancel.
    await userEvent.click(within(match).getByRole("button", { expanded: false }));
    expect(within(match).getByText("3 of 30: Dune", { exact: false })).toBeInTheDocument();
    expect(within(match).getAllByRole("button", { name: "Cancel" })).toHaveLength(2);
    expect(rowOf("KEPUB conversion")).not.toHaveClass("busy");
    expect(within(rowOf("KEPUB conversion")).getByText("Waiting for a free worker")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Running now" })).toBeNull(); // no section rows move into
  });

  it("says when nothing is running", async () => {
    setup([], [task({ key: "kepubify", title: "KEPUB conversion" })]);
    expect(await screen.findByText("Nothing is running")).toBeInTheDocument();
  });

  it("task rows say how many run and wait", async () => {
    setup([m1, m2], tasks);
    expect(await screen.findByText("65 % · 2 running · 3 waiting")).toBeInTheDocument();
    expect(screen.getByText("2 waiting")).toBeInTheDocument();
  });

  it("names the task a waiting one starts after", async () => {
    const apply = job({ id: 14, kind: "hardcover.metadata", status: "queued", title: "Apply Hardcover details to 18 books" });
    setup([m1], [tasks[0], task({ key: "hardcover.metadata", title: "Apply Hardcover details", waiting: 4, waitingFor: "Match books on Hardcover", active: apply })]);
    expect(await screen.findByText("Starts after “Match books on Hardcover”")).toBeInTheDocument();
    expect(screen.getByText("4 waiting")).toBeInTheDocument();
    expect(screen.queryByText(/free worker/)).toBeNull();
  });

  it("patches progress of a running run in place", async () => {
    const { qc } = setup([m1, m2], tasks);
    await screen.findByText("23 of 34: Livesuit (and 1 more)");
    patchJobTasks(qc, { ...m1, progress: 0.7, message: "24 of 34: Emma" });
    expect(await screen.findByText("24 of 34: Emma (and 1 more)")).toBeInTheDocument();
    expect(screen.getByText("70 % · 2 running · 3 waiting")).toBeInTheDocument();
  });

  it("rows keep their order while runs finish and start; counts update live", async () => {
    const { qc, server } = setup([m1, m2], tasks);
    await screen.findByText(/2 workers busy · 5 waiting/);
    const before = names();

    const m3 = job({ id: 14, kind: "hardcover.match", title: "Match 28 books on Hardcover", progress: 0, message: "1 of 28: Emma" });
    server.running = [m2, m3];
    server.tasks = [{ ...tasks[0], waiting: 2, active: m2 }, { ...tasks[1], waiting: 1 }];
    patchJobTasks(qc, { ...m1, status: "done", progress: 1 });
    patchJobTasks(qc, m3);
    expect(await screen.findByText(/2 workers busy · 3 waiting/, {}, { timeout: 2500 })).toBeInTheDocument();
    expect(screen.getByText("3 of 30: Dune (and 1 more)")).toBeInTheDocument();
    expect(screen.queryByText("23 of 34: Livesuit", { exact: false })).toBeNull();
    expect(names()).toEqual(before);

    // Everything done: the row stays where it was, no longer shaded.
    server.running = [];
    server.tasks = [{ ...tasks[0], running: 0, waiting: 0, active: undefined }, { ...tasks[1], waiting: 0, active: undefined }];
    patchJobTasks(qc, { ...m2, status: "done", progress: 1 });
    patchJobTasks(qc, { ...m3, status: "done", progress: 1 });
    expect(await screen.findByText("Nothing is running", {}, { timeout: 2500 })).toBeInTheDocument();
    expect(names()).toEqual(before);
    expect(rowOf("Match books on Hardcover")).not.toHaveClass("busy");
  });

  it("cancelling says so in place and never flips back to running", async () => {
    const { qc, server } = setup([m1, m2], tasks);
    await userEvent.click(within(await screen.findByText("23 of 34: Livesuit (and 1 more)").then((e) => e.closest(".task") as HTMLElement)).getByRole("button", { expanded: false }));
    server.cancelAnswer = m2; // still stopping when the server answers
    const run = screen.getByText("3 of 30: Dune", { exact: false }).closest(".task-run") as HTMLElement;
    await userEvent.click(within(run).getByRole("button", { name: "Cancel" }));
    expect(await screen.findByText("Cancelling…", { exact: false })).toBeInTheDocument();
    expect(screen.queryByText("3 of 30: Dune", { exact: false })).toBeNull();

    server.running = [m1];
    patchJobTasks(qc, { ...m2, status: "canceled" });
    expect(qc.getQueryData<Job[]>(keys.runningJobs)?.map((j) => j.id)).toEqual([11]);
    await waitFor(() => expect(screen.queryByText("Cancelling…", { exact: false })).toBeNull());
  });
});
