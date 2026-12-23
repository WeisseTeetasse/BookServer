import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { apiError, fetchMock, json, requests, serve } from "../test/http";
import {
  bookPercent, chapterAt, Clock, EVERY_MS, IDLE_MS, minutesLeft, newSession, Outbox, putReport, Tracker,
  type Outcome, type Places, type Report, type Unsent,
} from "./progress";

const SEC = 1000;
const places: Places = { place: null, otherPlace: null, lookupMinutes: 5 };

describe("the clock", () => {
  it("counts from the first turn, not from opening", () => {
    const c = new Clock(0, true);
    expect(c.seconds(60 * SEC)).toBe(0);
    c.turn(60 * SEC);
    expect(c.seconds(90 * SEC)).toBe(30);
  });

  it("stops five minutes after the last turn and goes on with the next", () => {
    const c = new Clock(0, true);
    c.turn(0);
    expect(c.seconds(IDLE_MS + 60 * SEC)).toBe(300);
    c.turn(IDLE_MS + 120 * SEC);
    expect(c.seconds(IDLE_MS + 130 * SEC)).toBe(310);
  });

  it("counts nothing while the window is not seen", () => {
    const c = new Clock(0, true);
    c.turn(0);
    c.setVisible(10 * SEC, false);
    c.setVisible(100 * SEC, true);
    expect(c.seconds(105 * SEC)).toBe(15);
  });

  it("counts a lookup's own seconds from its start", () => {
    const c = new Clock(0, true);
    c.turn(0);
    c.setLookup(20 * SEC, true);
    expect(c.lookupSeconds(27 * SEC)).toBe(7);
    expect(c.seconds(27 * SEC)).toBe(27);
    c.setLookup(30 * SEC, false);
    expect(c.lookupSeconds(40 * SEC)).toBe(0);
  });
});

describe("the tracker", () => {
  let sent: Report[];
  let tracker: Tracker;
  const at = (page: number) => ({ file: "c1.xhtml", span: `kobo.${page}.1`, page, pages: 9 });
  const pass = (ms: number) => vi.advanceTimersByTime(ms);

  beforeEach(() => {
    vi.useFakeTimers({ now: new Date("2026-03-01T10:00:00Z") });
    sent = [];
    tracker = new Tracker("window-1", (r) => sent.push(r));
  });
  afterEach(() => vi.useRealTimers());

  it("reports nothing before the first turn, also when the window goes", () => {
    pass(60 * SEC);
    tracker.settle();
    tracker.setVisible(false);
    tracker.jumped();
    expect(sent).toEqual([]);
  });

  it("reports the first turn at once, then at most every ten seconds, with the latest page", () => {
    tracker.turned(at(2));
    expect(sent).toEqual([{
      session: "window-1", at: "2026-03-01T10:00:00.000Z", file: "c1.xhtml", span: "kobo.2.1", page: 2, pages: 9,
      seconds: 0, lookup: false, lookupSeconds: 0, finished: false,
    }]);
    pass(3 * SEC);
    tracker.turned(at(3));
    pass(3 * SEC);
    tracker.turned(at(4));
    expect(sent).toHaveLength(1);
    pass(EVERY_MS - 6 * SEC);
    expect(sent).toHaveLength(2);
    expect(sent[1]).toMatchObject({ page: 4, seconds: 10 });
    pass(60 * SEC);
    expect(sent).toHaveLength(2);
  });

  it("tells the time read since the last report when the window goes", () => {
    tracker.turned(at(2));
    pass(42 * SEC);
    tracker.setVisible(false);
    expect(sent.map((r) => r.seconds)).toEqual([0, 42]);
    pass(100 * SEC);
    tracker.settle();
    expect(sent, "nothing new, nothing sent").toHaveLength(2);
  });

  it("after a jump tells what was read, and nothing of the new page until a turn", () => {
    tracker.turned(at(2));
    pass(20 * SEC);
    tracker.jumped();
    expect(sent[1]).toMatchObject({ page: 2, seconds: 20 });
    pass(30 * SEC);
    tracker.settle();
    expect(sent).toHaveLength(2);
    tracker.turned(at(7));
    expect(sent[2]).toMatchObject({ page: 7, seconds: 50 });
  });

  it("marks what is read in a lookup, and reading on as the place", () => {
    tracker.turned(at(2));
    tracker.setLookup(true);
    expect(tracker.lookup).toBe(true);
    pass(15 * SEC);
    tracker.turned(at(6));
    expect(sent.at(-1)).toMatchObject({ page: 6, lookup: true, lookupSeconds: 15 });
    pass(15 * SEC);
    tracker.turned(at(7));
    expect(sent.at(-1)).toMatchObject({ page: 7, lookup: true, lookupSeconds: 30 });
    tracker.readOn(at(7));
    expect(tracker.lookup).toBe(false);
    expect(sent.at(-1)).toMatchObject({ page: 7, lookup: false, lookupSeconds: 0, finished: false });
  });

  it("says finished once asked, also after opening on the last page", () => {
    tracker.finish(at(9));
    expect(sent).toHaveLength(1);
    expect(sent[0]).toMatchObject({ page: 9, finished: true, lookup: false });
  });

  it("notes how fast pages go, without pages passed by or long breaks", () => {
    tracker.turned(at(1));
    pass(2 * SEC);
    tracker.turned(at(2));
    pass(40 * SEC);
    tracker.turned(at(3));
    pass(IDLE_MS);
    tracker.turned(at(4));
    expect(tracker.pace).toEqual([40]);
  });

  it("names each window differently", () => {
    expect(newSession()).not.toBe(newSession());
    expect(newSession().length).toBeGreaterThanOrEqual(8);
    expect(newSession().length).toBeLessThanOrEqual(64);
  });
});

describe("the outbox", () => {
  const report = (over: Partial<Report> = {}): Report => ({
    session: "window-1", at: "2026-03-01T10:00:00.000Z", file: "c1.xhtml", span: "kobo.1.1", page: 1, pages: 9,
    seconds: 0, lookup: false, lookupSeconds: 0, finished: false, ...over,
  });
  const later: Outcome = { kind: "later" };
  const taken: Outcome = { kind: "taken", places };
  let outcome: Outcome;
  let posted: Unsent[];
  let answered: number[];
  let waiting: number[][];
  const boxes: Outbox[] = [];
  const box = () => {
    const b = new Outbox(
      (u) => answered.push(u.report.page),
      (w) => waiting.push(w),
      async (u) => {
        posted.push(u);
        return outcome;
      },
    );
    boxes.push(b);
    return b;
  };
  const idle = () => vi.advanceTimersByTimeAsync(0);
  const pages = (b: Outbox) => b.list().map((u) => u.report.page);

  beforeEach(() => {
    vi.useFakeTimers();
    localStorage.clear();
    outcome = later;
    posted = [];
    answered = [];
    waiting = [];
  });
  afterEach(() => {
    boxes.splice(0).forEach((b) => b.stop());
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it("keeps what did not get through, also for the next window, and sends oldest first", async () => {
    const first = box();
    first.add(7, report({ session: "a", page: 1 }));
    first.add(8, report({ session: "b", page: 2 }));
    await idle();
    expect(waiting.at(-1)).toEqual([7, 8]);
    first.stop();
    outcome = taken;
    posted = [];
    const next = box();
    await next.flush();
    expect(posted.map((u) => [u.bookId, u.report.page])).toEqual([[7, 1], [8, 2]]);
    expect(next.list()).toEqual([]);
    expect(answered).toEqual([1, 2]);
    expect(waiting.at(-1)).toEqual([]);
  });

  it("tries again by itself, waiting longer each time up to half a minute", async () => {
    box().add(7, report());
    await idle();
    expect(posted).toHaveLength(1);
    for (const wait of [5, 10, 20, 30, 30]) {
      const before = posted.length;
      await vi.advanceTimersByTimeAsync(wait * SEC - 1);
      expect(posted).toHaveLength(before);
      await vi.advanceTimersByTimeAsync(1);
      expect(posted).toHaveLength(before + 1);
    }
  });

  it("lets a later report of one window stand for the earlier one, but not across a lookup, a finish or a day", async () => {
    const b = box();
    b.add(7, report({ page: 1 }));
    b.add(7, report({ page: 2 }));
    expect(pages(b)).toEqual([2]);
    b.add(7, report({ page: 3, lookup: true }));
    b.add(7, report({ page: 4 }));
    b.add(7, report({ page: 5, finished: true }));
    b.add(7, report({ page: 6 }));
    b.add(7, report({ page: 7, at: "2026-03-03T10:00:00.000Z" }));
    expect(pages(b)).toEqual([2, 3, 4, 5, 6, 7]);
  });

  it("drops what the server refuses and goes on", async () => {
    outcome = { kind: "refused" };
    const b = box();
    b.add(7, report({ session: "a" }));
    b.add(7, report({ session: "b" }));
    await idle();
    expect(b.list()).toEqual([]);
    expect(answered).toEqual([]);
    expect(waiting.at(-1)).toEqual([]);
  });

  // Codex's reader audit, 2026-12-23: the click on "Finished" first settles
  // what was read, often within the same millisecond.
  it.each([
    ["Finished", (t: Tracker) => t.finish({ file: "c", span: "s.9", page: 9, pages: 9 }), { page: 9, finished: true, lookup: false }],
    ["Read on", (t: Tracker) => t.readOn({ file: "c", span: "s.9", page: 9, pages: 9 }), { page: 9, finished: false, lookup: false }],
  ])("delivers %s although the report before it has the same time", async (name, act, last) => {
    outcome = taken;
    const b = box();
    const t = new Tracker("window-1", (r) => b.add(7, r));
    if (name === "Read on") t.setLookup(true);
    t.turned({ file: "c", span: "s.8", page: 8, pages: 9 });
    await vi.advanceTimersByTimeAsync(12 * SEC);
    posted = [];
    act(t);
    await idle();
    expect(posted).toHaveLength(2);
    expect(posted[0].report.at).toBe(posted[1].report.at);
    expect(posted[1].report).toMatchObject(last);
    expect(b.list()).toEqual([]);
  });

  it("sends the reports an older version left, two of one time as well", async () => {
    const old = [{ bookId: 7, report: report({ page: 1 }) }, { bookId: 7, report: report({ page: 2, finished: true }) }];
    localStorage.setItem("bookserver.reader.reports", JSON.stringify(old));
    outcome = taken;
    const b = box();
    await b.flush();
    expect(posted).toEqual(old);
    expect(b.list()).toEqual([]);
  });

  it("holds back only the reports of the book the server cannot take, in their order", async () => {
    const b = box();
    b.add(1, report({ session: "a", page: 1 }));
    b.add(1, report({ session: "b", page: 2 }));
    b.add(2, report({ session: "c", page: 3 }));
    await idle();
    let sick = true;
    posted = [];
    waiting = [];
    vi.spyOn(b as unknown as { post(u: Unsent): Promise<Outcome> }, "post").mockImplementation(async (u) => {
      posted.push(u);
      return sick && u.bookId === 1 ? { kind: "failed" } : taken;
    });
    await vi.advanceTimersByTimeAsync(5 * SEC);
    expect(posted.map((u) => u.report.page)).toEqual([1, 3]);
    expect(pages(b)).toEqual([1, 2]);
    expect(waiting).toEqual([[1]]);
    sick = false;
    await vi.advanceTimersByTimeAsync(10 * SEC);
    expect(posted.map((u) => u.report.page)).toEqual([1, 3, 1, 2]);
    expect(waiting.at(-1)).toEqual([]);
  });

  it("asks no further when there is no answer at all", async () => {
    const b = box();
    b.add(1, report({ session: "a" }));
    b.add(2, report({ session: "b" }));
    await idle();
    expect(posted.map((u) => u.bookId)).toEqual([1]);
    expect(waiting.at(-1)).toEqual([1, 2]);
  });

  it("holds reports in the window when the store takes nothing", async () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("full", "QuotaExceededError");
    });
    const b = box();
    b.add(7, report({ page: 3 }));
    await idle();
    expect(pages(b)).toEqual([3]);
    outcome = taken;
    await b.flush();
    expect(answered).toEqual([3]);
    expect(pages(b)).toEqual([]);
  });
});

describe("sending one report", () => {
  const unsent: Unsent = {
    bookId: 7,
    report: { session: "window-1", at: "2026-03-01T10:00:00.000Z", file: "c1.xhtml", span: "kobo.1.1", page: 1, pages: 9, seconds: 3, lookup: false, lookupSeconds: 0, finished: false },
  };
  /** Sends it to a server that answers with `status`, and keeps what arrived. */
  const answer = async (status: number) => {
    serve({ "PUT /api/reader/7/place": () => (status === 200 ? json(places) : apiError(status)) });
    return (await putReport(unsent)).kind;
  };

  it("sends it so that it outlives the window", async () => {
    expect(await answer(200)).toBe("taken");
    expect(requests.map((r) => [r.method, r.path, r.body])).toEqual([["PUT", "/api/reader/7/place", unsent.report]]);
    expect((fetchMock.mock.calls.at(-1)![0] as Request).keepalive).toBe(true);
  });

  it.each([
    [400, "refused"], [404, "refused"], [409, "refused"],
    [408, "failed"], [429, "failed"], [500, "failed"], [503, "failed"],
  ])("after %i it is %s", async (status, kind) => {
    expect(await answer(status)).toBe(kind);
  });

  it("waits when the server cannot be reached", async () => {
    serve({ "PUT /api/reader/7/place": () => Promise.reject(new TypeError("Load failed")) });
    expect((await putReport(unsent)).kind).toBe("later");
  });
});

describe("what the bars say", () => {
  const chapters = [
    { file: "a", start: 0, share: 0.25 },
    { file: "b", start: 0.25, share: 0.75 },
  ];

  it("gives the book percent of a page, and 100 at the end", () => {
    expect(bookPercent(chapters, "a", 1, 10, false)).toBe(0);
    expect(bookPercent(chapters, "b", 3, 4, false)).toBe(63);
    expect(bookPercent(chapters, "b", 4, 4, true)).toBe(100);
    expect(bookPercent(chapters, "x", 1, 1, false)).toBeNull();
  });

  it("finds the chapter at a share of the book", () => {
    expect(chapterAt(chapters, 0)).toEqual({ file: "a", share: 0 });
    expect(chapterAt(chapters, 0.625)).toEqual({ file: "b", share: 0.5 });
    expect(chapterAt(chapters, 1)!.share).toBeLessThan(1);
    expect(chapterAt([], 0.5)).toBeNull();
  });

  it("guesses the minutes left from the median of the last pages, else about a minute a printed page", () => {
    expect(minutesLeft(0, 2, [])).toBe(0);
    expect(minutesLeft(10, 1, [])).toBe(11);
    expect(minutesLeft(10, 2, [])).toBe(22);
    expect(minutesLeft(10, 2, [30, 600, 30])).toBe(5);
    expect(minutesLeft(10, 2, [30, 30])).toBe(22);
    expect(minutesLeft(1, 1, [5, 5, 5])).toBe(1);
  });
});
