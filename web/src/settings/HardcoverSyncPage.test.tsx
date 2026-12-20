// Settings > Hardcover sync: every rule is a setting saved at once, the
// preview shows what a sync would do, conflicts can be decided here, and a
// failed load says so (with Try again) instead of loading forever.
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { HardcoverSyncPage } from "./HardcoverSyncPage";
import type { SyncChange, SyncSettings, SyncStatus } from "../api/hcsync";
import { apiError, deferred, fetchMock, json, noAnswer, sent, serve, write, writes, type Req } from "../test/http";
import { job } from "../test/data";
import { renderAt } from "../test/render";

const SETTINGS: SyncSettings = {
  enabled: true,
  status: "both",
  progress: "toHardcover",
  rating: "both",
  dates: "both",
  lists: "off",
  statusFromHardcover: "all",
  conflicts: "newest",
  push: "instant",
  batchMinutes: 15,
  addToHardcover: true,
  hardcoverOnly: "list",
  libraryOnly: "list",
};

const status = (s: Partial<SyncSettings> = {}, p: Partial<SyncStatus> = {}): SyncStatus => ({
  settings: { ...SETTINGS, ...s },
  queued: 2,
  retrying: 0,
  conflicts: 1,
  linked: 42,
  hardcoverOnly: 3,
  libraryOnly: 5,
  ...p,
});

const change = (p: Partial<SyncChange>): SyncChange => ({
  bookId: 1, hardcoverBookId: 501, title: "Quiet Harbour", field: "status", direction: "toHardcover", from: "want", to: "reading", outcome: "planned", ...p,
});

type Opts = {
  sync?: (r: Req, n: number) => Response | Promise<Response>;
  put?: (r: Req) => Response | Promise<Response>;
  preview?: SyncChange[];
  /** Answers the preview requests (n counts from 1); default: `preview`. */
  previewAnswer?: (r: Req, n: number) => Response | Promise<Response>;
  conflicts?: boolean;
  resolve?: () => Response;
  tasks?: object[];
};

function setup(o: Opts = {}) {
  let n = 0;
  let previews = 0;
  let saved: SyncSettings | undefined; // what a PUT stored, like the server
  serve((r) => {
    switch (`${r.method} ${r.path}`) {
      case "GET /api/hardcover":
        return json({ configured: true, tokenRejected: false, user: { id: 1, username: "reader" }, counts: { lists: 0, userBooks: 0, matches: {} } });
      case "GET /api/hardcover/sync":
        return o.sync ? o.sync(r, ++n) : json(status(saved));
      case "PUT /api/hardcover/sync/settings":
        if (o.put) return o.put(r);
        saved = r.body as SyncSettings;
        return json(saved);
      case "POST /api/hardcover/sync/preview":
        return o.previewAnswer ? o.previewAnswer(r, ++previews) : json({ items: o.preview ?? [] });
      case "GET /api/hardcover/sync/log":
        return json({ items: [] });
      case "GET /api/hardcover/sync/conflicts":
        return json({
          items: o.conflicts
            ? [{ bookId: 7, title: "Night Ferry", field: "rating", libraryValue: "4", hardcoverValue: "3", detectedAt: "2026-12-17T10:00:00Z" }]
            : [],
        });
      case "GET /api/review":
        return json({
          items: o.conflicts
            ? [{ id: 33, kind: "hardcover.conflict", book: { id: 7, uuid: "x", title: "Night Ferry", authors: [], status: "read", addedAt: "2026-12-01T10:00:00Z" }, actions: ["keepLibrary", "keepHardcover"], createdAt: "2026-12-17T10:00:00Z" }]
            : [],
          total: o.conflicts ? 1 : 0,
          byKind: {},
        });
      case "POST /api/review/33/resolve":
        return o.resolve ? o.resolve() : json({ id: 33 });
      case "GET /api/jobs/tasks":
        return json({ items: o.tasks ?? [] });
      case "GET /api/hardcover/sync/one-sided":
        return json({ hardcoverOnly: [], libraryOnly: [] });
      case "POST /api/hardcover/sync/run":
      case "POST /api/hardcover/refresh":
        return json(job({ kind: "hardcover.sync" }), 202);
    }
    return noAnswer(r);
  });
  const user = userEvent.setup();
  return { ...renderAt(<HardcoverSyncPage />, { url: "/settings/hardcover" }), user };
}

const lastPut = () => sent("PUT", "/api/hardcover/sync/settings").at(-1)?.body as SyncSettings | undefined;
const rule = (label: string) => screen.getByText(label).closest(".rule") as HTMLElement;

describe("Hardcover sync page", () => {
  it("disables Fetch and Sync now while one of them runs", async () => {
    const t = (kind: string, key: string) => ({ key, kind, title: kind, recurring: false, runs: 0, failedRuns: 0, recent: [], running: 1, waiting: 0, active: job({ kind }) });
    setup({ tasks: [t("hardcover.refresh", "hardcover.refresh.full"), t("hardcover.sync", "hardcover.sync")] });
    expect(await screen.findByRole("button", { name: "Fetching…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Syncing…" })).toBeDisabled();
  });

  it("enables Fetch when nothing runs", async () => {
    setup({ tasks: [] });
    expect(await screen.findByRole("button", { name: "Fetch from Hardcover" })).toBeEnabled();
  });

  // BUG (fixed with this test): a failed status request left the page on
  // "Loading…" for good.
  it("says so when the sync state cannot be loaded, and Try again loads it", async () => {
    const { user } = setup({ sync: (_r, n) => (n === 1 ? apiError(500, "database is locked") : json(status())) });
    expect(await screen.findByText(/Could not load the sync settings: database is locked/)).toBeInTheDocument();
    expect(screen.queryByText("Loading…")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("heading", { name: "Two-way sync" })).toBeInTheDocument();
  });

  it("shows the connection and the sync state", async () => {
    setup();
    expect(await screen.findByText("reader")).toBeInTheDocument();
    const stat = (label: string) => screen.getByText(label).closest(".stat");
    expect(stat("linked books")).toHaveTextContent("42");
    expect(stat("waiting")).toHaveTextContent("2");
  });

  it("switching sync off saves all rules with enabled false, and Sync now is then off", async () => {
    const { user } = setup();
    const sw = await screen.findByRole("switch", { name: "Two-way sync" });
    expect(sw).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("button", { name: "Sync now" })).toBeEnabled();
    await user.click(sw);
    await waitFor(() => expect(lastPut()).toEqual({ ...SETTINGS, enabled: false }));
    expect(screen.getByRole("switch", { name: "Two-way sync" })).toHaveAttribute("aria-checked", "false");
    expect(screen.getByRole("button", { name: "Sync now" })).toBeDisabled();
  });

  it("changing a direction saves that field only", async () => {
    const { user } = setup();
    await screen.findByRole("heading", { name: "Two-way sync" });
    await user.click(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" }));
    await waitFor(() => expect(lastPut()).toEqual({ ...SETTINGS, rating: "fromHardcover" }));
  });

  it("progress can only go to Hardcover (it comes from the Kobo)", async () => {
    setup();
    await screen.findByRole("heading", { name: "Two-way sync" });
    const opts = within(rule("Reading progress")).getAllByRole("radio").map((b) => b.textContent);
    expect(opts).toEqual(["To Hardcover", "Off"]);
  });

  it("which statuses come from Hardcover only matters when status comes from Hardcover", async () => {
    setup({ sync: () => json(status({ status: "toHardcover" })) });
    await screen.findByRole("heading", { name: "Two-way sync" });
    for (const b of within(rule("Statuses taken from Hardcover")).getAllByRole("radio")) expect(b).toBeDisabled();
  });

  it("Sync now starts a sync", async () => {
    const { user } = setup();
    await user.click(await screen.findByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(sent("POST", "/api/hardcover/sync/run")).toHaveLength(1));
  });

  it("Sync now waits for a rule change still being saved, so it runs under the rules shown (BS-48)", async () => {
    const answer = deferred<Response>();
    const { user } = setup({ put: () => answer.promise });
    await screen.findByRole("heading", { name: "Two-way sync" });
    await user.click(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" }));
    await user.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(sent("PUT", "/api/hardcover/sync/settings")).toHaveLength(1));
    await new Promise((r) => setTimeout(r, 50));
    expect(sent("POST", "/api/hardcover/sync/run")).toHaveLength(0);
    answer.resolve(json({ ...SETTINGS, rating: "fromHardcover" }));
    await waitFor(() => expect(sent("POST", "/api/hardcover/sync/run")).toHaveLength(1));
    expect(writes().map((w) => `${w.method} ${w.path}`).filter((w) => !w.endsWith("/preview"))).toEqual(["PUT /api/hardcover/sync/settings", "POST /api/hardcover/sync/run"]);
  });

  it("rule changes are saved one after the other, and an earlier save never shows older rules (BS-48)", async () => {
    let stored = SETTINGS;
    const answers = [deferred<Response>(), deferred<Response>()];
    let puts = 0;
    const { user } = setup({
      sync: () => json(status(stored)),
      put: (r) => {
        const body = r.body as SyncSettings;
        return answers[puts++].promise.then((res) => ((stored = body), res));
      },
    });
    await screen.findByRole("heading", { name: "Two-way sync" });
    await user.click(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" }));
    await user.click(within(rule("Start and finish dates")).getByRole("radio", { name: "Off" }));
    await waitFor(() => expect(sent("PUT", "/api/hardcover/sync/settings")).toHaveLength(1));
    answers[0].resolve(json({ ...SETTINGS, rating: "fromHardcover" }));
    await waitFor(() => expect(sent("PUT", "/api/hardcover/sync/settings")).toHaveLength(2));
    expect(lastPut()).toEqual({ ...SETTINGS, rating: "fromHardcover", dates: "off" });
    // The first answer is in, the second save still waits: the page keeps the newest rules.
    expect(within(rule("Start and finish dates")).getByRole("radio", { name: "Off" })).toHaveAttribute("aria-checked", "true");
    answers[1].resolve(json({ ...SETTINGS, rating: "fromHardcover", dates: "off" }));
    await waitFor(() => expect(sent("GET", "/api/hardcover/sync").length).toBeGreaterThan(1));
    expect(within(rule("Start and finish dates")).getByRole("radio", { name: "Off" })).toHaveAttribute("aria-checked", "true");
    expect(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" })).toHaveAttribute("aria-checked", "true");
  });

  // Pass-3 review, point 2: a Sync now queued behind a rule change that
  // could not be saved must not run under the old rules.
  it("a failed rule save stops the Sync now clicked behind it, and the page shows the saved rules", async () => {
    const answer = deferred<Response>();
    const { user } = setup({ put: () => answer.promise });
    await screen.findByRole("heading", { name: "Two-way sync" });
    await user.click(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" }));
    await user.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(sent("PUT", "/api/hardcover/sync/settings")).toHaveLength(1));
    answer.resolve(apiError(500, "database is locked"));
    expect(await screen.findByText(/database is locked/)).toBeInTheDocument();
    expect(await screen.findByText(/Sync now did not start/)).toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 50));
    expect(sent("POST", "/api/hardcover/sync/run")).toHaveLength(0);
    // The rules shown are the ones the server has.
    await waitFor(() => expect(within(rule("Rating")).getByRole("radio", { name: "Both ways" })).toHaveAttribute("aria-checked", "true"));
    // A later Sync now under those rules runs.
    await user.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(sent("POST", "/api/hardcover/sync/run")).toHaveLength(1));
  });

  it("a status answer older than a rule change still being saved neither shows nor saves older rules", async () => {
    const answers = [deferred<Response>(), deferred<Response>()];
    let puts = 0;
    // The server still has the original rules until a save is answered.
    const { user, qc } = setup({ sync: () => json(status()), put: () => answers[puts++].promise });
    await screen.findByRole("heading", { name: "Two-way sync" });
    await user.click(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" }));
    await waitFor(() => expect(sent("PUT", "/api/hardcover/sync/settings")).toHaveLength(1));
    // A live update makes the page ask for the state while the save waits.
    const before = sent("GET", "/api/hardcover/sync").length;
    await qc.invalidateQueries({ queryKey: ["hardcover", "sync"] });
    await waitFor(() => expect(sent("GET", "/api/hardcover/sync").length).toBeGreaterThan(before));
    expect(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" })).toHaveAttribute("aria-checked", "true");
    // The next change builds on the rules shown, not on the old answer.
    await user.click(within(rule("Start and finish dates")).getByRole("radio", { name: "Off" }));
    answers[0].resolve(json({ ...SETTINGS, rating: "fromHardcover" }));
    await waitFor(() => expect(sent("PUT", "/api/hardcover/sync/settings")).toHaveLength(2));
    expect(lastPut()).toEqual({ ...SETTINGS, rating: "fromHardcover", dates: "off" });
    answers[1].resolve(json({ ...SETTINGS, rating: "fromHardcover", dates: "off" }));
  });

  it("shows the server's refusal when a rule cannot be saved", async () => {
    const { user } = setup({ put: () => apiError(400, "push: unknown value") });
    await screen.findByRole("heading", { name: "Two-way sync" });
    await user.click(within(rule("Send changes to Hardcover")).getByRole("radio", { name: "Only on Sync now" }));
    expect(await screen.findByText("push: unknown value")).toBeInTheDocument();
  });

  it("the preview counts what a sync would do, with sync switched on", async () => {
    setup({
      sync: () => json(status({ enabled: false })),
      preview: [
        change({}),
        change({ bookId: 2, title: "Night Ferry", field: "rating", direction: "fromHardcover", from: "", to: "4" }),
        change({ bookId: 3, title: "Third", direction: "none", outcome: "conflict" }),
      ],
    });
    await screen.findByRole("heading", { name: "Preview" });
    const panel = screen.getByRole("heading", { name: "Preview" }).closest("section") as HTMLElement;
    await within(panel).findByText("Night Ferry");
    const stat = (label: string) => within(panel).getByText(label).closest(".stat");
    expect(stat("to Hardcover")).toHaveTextContent("1");
    expect(stat("from Hardcover")).toHaveTextContent("1");
    expect(stat("conflicts")).toHaveTextContent("1");
    expect((sent("POST", "/api/hardcover/sync/preview")[0]?.body as SyncSettings).enabled).toBe(true);
  });

  // BS-15: both are part of a sync, so the sides do not agree yet.
  it("the preview shows a waiting review and progress taken over once", async () => {
    setup({
      preview: [
        change({ field: "review", from: "", to: "15 characters", message: "your review waits to be sent" }),
        change({ bookId: 2, title: "Night Ferry", field: "progress", direction: "fromHardcover", from: "", to: "40", message: "taken over once, as a start for the Kobo" }),
      ],
    });
    const review = (await screen.findByRole("link", { name: "Quiet Harbour" })).closest("tr");
    expect(review).toHaveTextContent("Review→ HCnone → 15 characters · your review waits to be sent");
    expect(screen.getByRole("link", { name: "Night Ferry" }).closest("tr")).toHaveTextContent("Progress← HCnone → 40 % · taken over once");
    expect(screen.queryByText("Library and Hardcover agree.")).toBeNull();
  });

  it("the preview says both sides agree when there is nothing to do", async () => {
    setup({ preview: [] });
    expect(await screen.findByText("Library and Hardcover agree.")).toBeInTheDocument();
  });

  // BS-47: the preview said "agree" while it was still comparing, or after
  // the comparison failed.
  it("says it is comparing while the preview loads, not that both sides agree", async () => {
    const never = deferred<Response>();
    setup({ previewAnswer: () => never.promise });
    const panel = (await screen.findByRole("heading", { name: "Preview" })).closest("section") as HTMLElement;
    expect(await within(panel).findByText("Comparing your library with Hardcover…")).toBeInTheDocument();
    expect(within(panel).queryByText("Library and Hardcover agree.")).toBeNull();
    expect(within(panel).queryByText("to Hardcover")).toBeNull(); // no counts yet
  });

  it("a failed preview says so, and Try again asks again", async () => {
    const { user } = setup({ previewAnswer: (_r, n) => (n === 1 ? apiError(500, "database is locked") : json({ items: [] })) });
    const panel = (await screen.findByRole("heading", { name: "Preview" })).closest("section") as HTMLElement;
    expect(await within(panel).findByText("Could not compare: database is locked")).toBeInTheDocument();
    expect(within(panel).queryByText("Library and Hardcover agree.")).toBeNull();
    expect(within(panel).queryByText("to Hardcover")).toBeNull();
    await user.click(within(panel).getByRole("button", { name: "Try again" }));
    expect(await within(panel).findByText("Library and Hardcover agree.")).toBeInTheDocument();
    expect(sent("POST", "/api/hardcover/sync/preview")).toHaveLength(2);
  });

  // PERF-01: every preview compares the whole library, so rules changed in
  // quick succession are asked about once, and a question no longer wanted
  // is cancelled.
  it("rules changed in quick succession ask for one preview, and the old one is cancelled", async () => {
    const first = deferred<Response>();
    const { user } = setup({ previewAnswer: (_r, n) => (n === 1 ? first.promise : json({ items: [] })) });
    const panel = (await screen.findByRole("heading", { name: "Preview" })).closest("section") as HTMLElement;
    await waitFor(() => expect(sent("POST", "/api/hardcover/sync/preview")).toHaveLength(1));
    const push = within(rule("Send changes to Hardcover"));
    await user.click(push.getByRole("radio", { name: "Only on Sync now" }));
    await user.click(push.getByRole("radio", { name: "Every 15 min" }));
    expect(await within(panel).findByText("Library and Hardcover agree.")).toBeInTheDocument();
    const previews = sent("POST", "/api/hardcover/sync/preview");
    expect(previews).toHaveLength(2);
    expect((previews[1].body as SyncSettings).push).toBe("batched");
    // The first question was cancelled when the rules changed.
    const firstCall = fetchMock.mock.calls.find(([input]) => input instanceof Request && input.url.endsWith("/sync/preview"));
    expect((firstCall?.[0] as Request).signal.aborted).toBe(true);
    // Nothing more is asked once the rules settled.
    await new Promise((r) => setTimeout(r, 400));
    expect(sent("POST", "/api/hardcover/sync/preview")).toHaveLength(2);
  });

  // Pass-3 review, point 3: while the preview for new rules is not in, the
  // old answer is not shown as current (no "agree", no counts as final).
  it("after a rule change the old preview is not shown as current until the new one is in", async () => {
    const second = deferred<Response>();
    const { user } = setup({ previewAnswer: (_r, n) => (n === 1 ? json({ items: [] }) : second.promise) });
    const panel = (await screen.findByRole("heading", { name: "Preview" })).closest("section") as HTMLElement;
    expect(await within(panel).findByText("Library and Hardcover agree.")).toBeInTheDocument();
    await user.click(within(rule("Rating")).getByRole("radio", { name: "From Hardcover" }));
    // At once, before the settling wait is over.
    expect(within(panel).queryByText("Library and Hardcover agree.")).toBeNull();
    expect(within(panel).getByText("Comparing your library with Hardcover…")).toBeInTheDocument();
    await waitFor(() => expect(sent("POST", "/api/hardcover/sync/preview")).toHaveLength(2));
    expect(within(panel).queryByText("Library and Hardcover agree.")).toBeNull();
    second.resolve(json({ items: [change({ field: "rating", direction: "fromHardcover", from: "", to: "4" })] }));
    expect(await within(panel).findByText("Quiet Harbour")).toBeInTheDocument();
    expect(within(panel).getByText("from Hardcover").closest(".stat")).toHaveTextContent("1");
  });

  it.each([
    ["Keep library", "keepLibrary"],
    ["Keep Hardcover", "keepHardcover"],
  ])("a conflict can be decided here: %s resolves its review item", async (name, action) => {
    const { user } = setup({ conflicts: true });
    const panel = (await screen.findByRole("heading", { name: "Waiting for you" })).closest("section") as HTMLElement;
    expect(within(panel).getByText("Night Ferry")).toBeInTheDocument();
    const keep = within(panel).getByRole("button", { name });
    await waitFor(() => expect(keep).toBeEnabled());
    await user.click(keep);
    await waitFor(() => expect(sent("POST", "/api/review/33/resolve")).toHaveLength(1));
    // The preview is a POST too, but changes nothing.
    expect(writes().filter((w) => w.path !== "/api/hardcover/sync/preview")).toEqual([
      write("POST", "/api/review/33/resolve", { action, seen: [{ field: "rating", libraryValue: "4", hardcoverValue: "3" }] }),
    ]);
  });

  it("a conflict decided on old values stays and says so", async () => {
    const { user } = setup({ conflicts: true, resolve: () => apiError(409, "the values changed since they were shown; look at them again") });
    const keep = await screen.findByRole("button", { name: "Keep Hardcover" });
    await waitFor(() => expect(keep).toBeEnabled());
    const before = sent("GET", "/api/hardcover/sync/conflicts").length;
    await user.click(keep);
    expect(await screen.findByRole("alert")).toHaveTextContent("nothing was done");
    await waitFor(() => expect(sent("GET", "/api/hardcover/sync/conflicts").length).toBeGreaterThan(before));
    expect(screen.getByRole("button", { name: "Keep Hardcover" })).toBeEnabled();
  });

  it("shows a book taken off a Hardcover list, without a link when it is not in the library", async () => {
    const left = { field: "list", from: "Up Next", to: "", outcome: "done" as const, message: "started reading" };
    setup({ preview: [change({ ...left, title: "Mine" }), change({ ...left, bookId: 0, title: "Audiobook" })] });
    const row = (await screen.findByText("Audiobook")).closest("tr")!;
    expect(row).toHaveTextContent(/List.*Up Next → none.*started reading/);
    expect(within(row).queryByRole("link")).toBeNull();
    expect(screen.getByRole("link", { name: "Mine" })).toHaveAttribute("href", "/books/1");
  });

  it("a list removal that waits for the status counts as planned and says what it waits for", async () => {
    setup({ preview: [change({ field: "list", from: "Up Next", to: "", message: "started reading; after its status is compared and sent" })] });
    const row = (await screen.findByRole("link", { name: "Quiet Harbour" })).closest("tr")!;
    expect(row).toHaveTextContent("List→ HCUp Next → none · started reading; after its status is compared and sent");
    const panel = row.closest("section") as HTMLElement;
    expect(within(panel).getByText("to Hardcover").closest(".stat")).toHaveTextContent("1");
    expect(screen.queryByText("Library and Hardcover agree.")).toBeNull();
  });
});
