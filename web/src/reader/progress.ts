// What the reader tells the server: which sentence is on screen and how long
// was read. The page only reports these facts; what they count for is the
// server's business. Reports wait in localStorage until they got through, so
// that a gap in the signal loses nothing.
import { api } from "../api/client";
import type { components } from "../api/schema";

export type Report = components["schemas"]["ReaderReport"];
export type Places = components["schemas"]["ReaderPlaces"];

/** Time counts while a page was turned in the last so long. */
export const IDLE_MS = 5 * 60_000;
/** While pages turn, a report goes at most this often. */
export const EVERY_MS = 10_000;
/** A page read in less than this was only passed by. */
const PASSED_MS = 5_000;

/** A name nobody else has, for a window or a waiting report (the usual UUID call does not exist over plain http). */
export function newSession(): string {
  const random = crypto.getRandomValues(new Uint32Array(2));
  return `w${Date.now().toString(36)}-${random[0].toString(36)}${random[1].toString(36)}`;
}

/** The seconds of reading: only while the window is seen and pages turn. */
export class Clock {
  private ms = 0;
  private lookupMs = 0;
  private turnedAt = -Infinity;
  private lookup = false;

  constructor(private last: number, private visible: boolean) {}

  private advance(now: number): void {
    if (this.visible) {
      const counted = Math.max(0, Math.min(now, this.turnedAt + IDLE_MS) - this.last);
      this.ms += counted;
      if (this.lookup) this.lookupMs += counted;
    }
    this.last = now;
  }

  turn(now: number): void {
    this.advance(now);
    this.turnedAt = now;
  }

  setVisible(now: number, visible: boolean): void {
    this.advance(now);
    this.visible = visible;
  }

  /** Starts or ends a lookup; its own seconds start again. */
  setLookup(now: number, lookup: boolean): void {
    this.advance(now);
    this.lookup = lookup;
    this.lookupMs = 0;
  }

  seconds(now: number): number {
    this.advance(now);
    return Math.floor(this.ms / 1000);
  }

  lookupSeconds(now: number): number {
    this.advance(now);
    return Math.floor(this.lookupMs / 1000);
  }
}

/** The page on screen, as a report names it. */
export interface Shown { file: string; span: string; page: number; pages: number }

/**
 * Decides when to report. Nothing goes out before a page was turned, and after
 * a jump nothing until the next turn: opening a book is not reading it.
 */
export class Tracker {
  private readonly clock: Clock;
  private shown: Shown | null = null;
  private armed = false;
  private dirty = false;
  private sentSeconds = 0;
  private sentAt = -Infinity;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private turnedAt = -Infinity;
  private lookingUp = false;
  /** Seconds between the last turns, for the time left in a chapter. */
  readonly pace: number[] = [];

  constructor(
    private readonly session: string,
    private readonly send: (r: Report) => void,
    visible = true,
    private readonly now: () => number = () => Date.now(),
  ) {
    this.clock = new Clock(now(), visible);
  }

  get lookup(): boolean {
    return this.lookingUp;
  }

  turned(shown: Shown): void {
    const now = this.now();
    const took = now - this.turnedAt;
    if (took >= PASSED_MS && took < IDLE_MS) {
      this.pace.push(took / 1000);
      if (this.pace.length > 15) this.pace.shift();
    }
    this.turnedAt = now;
    this.clock.turn(now);
    this.shown = shown;
    this.armed = true;
    this.dirty = true;
    const wait = this.sentAt + EVERY_MS - now;
    if (wait <= 0) this.emit();
    else
      this.timer ??= setTimeout(() => {
        this.timer = undefined;
        if (this.armed && this.dirty) this.emit();
      }, wait);
  }

  /** Sends what has not gone out yet, at once. */
  settle(): void {
    clearTimeout(this.timer);
    this.timer = undefined;
    if (this.armed && (this.dirty || this.clock.seconds(this.now()) > this.sentSeconds)) this.emit();
  }

  /** The page moved without a turn: what was read is told, the new page not. */
  jumped(): void {
    this.settle();
    this.armed = false;
  }

  /** A lookup starts, or ends by going back. */
  setLookup(on: boolean): void {
    this.jumped();
    this.lookingUp = on;
    this.clock.setLookup(this.now(), on);
  }

  /** "Read on from here": the looked-up page is the place. */
  readOn(shown: Shown): void {
    this.setLookup(false);
    this.shown = shown;
    this.armed = true;
    this.emit();
  }

  finish(shown: Shown): void {
    this.setLookup(false);
    this.shown = shown;
    this.armed = true;
    this.emit(true);
  }

  setVisible(visible: boolean): void {
    this.clock.setVisible(this.now(), visible);
    if (!visible) this.settle();
  }

  private emit(finished = false): void {
    const shown = this.shown;
    if (!shown) return;
    const now = this.now();
    const seconds = this.clock.seconds(now);
    this.dirty = false;
    this.sentSeconds = seconds;
    this.sentAt = now;
    this.send({
      session: this.session,
      at: new Date(now).toISOString(),
      ...shown,
      seconds,
      lookup: this.lookingUp,
      lookupSeconds: this.lookingUp ? this.clock.lookupSeconds(now) : 0,
      finished,
    });
  }
}

// ---- getting reports through ----

/** `id` names the entry in the queue; one kept by an older version has none. */
export interface Unsent { bookId: number; report: Report; id?: string }

/** `failed`: the server answered, but could not take this one now. `later`: no answer. */
export type Outcome = { kind: "taken"; places: Places } | { kind: "refused" } | { kind: "failed" } | { kind: "later" };

const KEY = "bookserver.reader.reports";
const ANSWER_MS = 20_000;

export async function putReport({ bookId, report }: Unsent): Promise<Outcome> {
  const stop = new AbortController();
  const timer = setTimeout(() => stop.abort(), ANSWER_MS);
  try {
    // keepalive: the report goes through although the window is closing.
    const res = await api.PUT("/reader/{bookId}/place", {
      params: { path: { bookId } },
      body: report,
      keepalive: true,
      signal: stop.signal,
    });
    if (res.data) return { kind: "taken", places: res.data };
    const s = res.response.status;
    return s >= 500 || s === 408 || s === 429 ? { kind: "failed" } : { kind: "refused" };
  } catch {
    return { kind: "later" };
  } finally {
    clearTimeout(timer);
  }
}

const day = (at: string) => new Date(at).toDateString();

/** Of two reports of one window, the later one says all the earlier one said. */
function replaces(next: Report, old: Report): boolean {
  return next.session === old.session && next.lookup === old.lookup && !old.finished && !next.finished && day(next.at) === day(old.at);
}

/**
 * The queue without one entry. Only by its id: a window can say two things in
 * one millisecond (what was read, then "Finished"), and both must arrive.
 */
function without(list: Unsent[], sent: Unsent): Unsent[] {
  const i = list.findIndex((u) => (sent.id ? u.id === sent.id : !u.id && JSON.stringify(u) === JSON.stringify(sent)));
  return i < 0 ? list : list.toSpliced(i, 1);
}

/**
 * The reports that wait, oldest first, shared by all reader windows. Those of
 * one book go out in order; one the server cannot take holds back only its own
 * book's.
 */
export class Outbox {
  private memory: Unsent[] = [];
  /** localStorage took the last change not: what is in memory counts. */
  private unstored = false;
  private busy = false;
  private pause = 5000;
  private timer: ReturnType<typeof setTimeout> | undefined;

  constructor(
    private readonly answered: (u: Unsent, places: Places) => void = () => {},
    /** The books whose reports wait because they did not get through. */
    private readonly waiting: (books: number[]) => void = () => {},
    private readonly post: (u: Unsent) => Promise<Outcome> = putReport,
  ) {}

  list(): Unsent[] {
    if (this.unstored) return this.memory;
    try {
      const stored = JSON.parse(localStorage.getItem(KEY) ?? "[]") as Unsent[];
      return Array.isArray(stored) ? stored : this.memory;
    } catch {
      return this.memory;
    }
  }

  private keep(list: Unsent[]): void {
    this.memory = list;
    try {
      localStorage.setItem(KEY, JSON.stringify(list));
      this.unstored = false;
    } catch {
      this.unstored = true;
      // Private browsing or a full store: they wait in this window only.
    }
  }

  add(bookId: number, report: Report): void {
    const list = this.list();
    const last = list.findLastIndex((u) => u.report.session === report.session);
    if (last >= 0 && replaces(report, list[last].report)) list.splice(last, 1);
    this.keep([...list, { bookId, report, id: newSession() }]);
    void this.flush();
  }

  async flush(): Promise<void> {
    if (this.busy) return;
    this.busy = true;
    clearTimeout(this.timer);
    /** Books that wait for the next try. */
    const held = new Set<number>();
    const next = () => this.list().find((u) => !held.has(u.bookId));
    try {
      for (let u = next(); u; u = next()) {
        const outcome = await this.post(u);
        if (outcome.kind === "later") {
          for (const { bookId } of this.list()) held.add(bookId);
        } else if (outcome.kind === "failed") {
          held.add(u.bookId);
        } else {
          this.keep(without(this.list(), u));
          this.pause = 5000;
          if (outcome.kind === "taken") this.answered(u, outcome.places);
        }
      }
      this.waiting([...held]);
      if (held.size) {
        this.timer = setTimeout(() => void this.flush(), this.pause);
        this.pause = Math.min(30_000, this.pause * 2);
      }
    } finally {
      this.busy = false;
    }
  }

  stop(): void {
    clearTimeout(this.timer);
  }
}

// ---- what the bars say ----

interface ChapterShare { file: string; start: number; share: number }

/** How far through the book the page on screen is, in percent. */
export function bookPercent(chapters: ChapterShare[], file: string, page: number, pages: number, atEnd: boolean): number | null {
  const c = chapters.find((c) => c.file === file);
  if (!c) return null;
  return atEnd ? 100 : Math.round((c.start + (c.share * (page - 1)) / pages) * 100);
}

/** The chapter at a share of the book, and how far into it that is. */
export function chapterAt(chapters: ChapterShare[], at: number): { file: string; share: number } | null {
  const c = chapters.findLast((c) => c.start <= at) ?? chapters[0];
  if (!c) return null;
  return { file: c.file, share: c.share > 0 ? Math.min(0.999999, Math.max(0, (at - c.start) / c.share)) : 0 };
}

/**
 * Minutes to the end of the chapter, from how fast the last pages went; before
 * there is enough of that, from about a minute a printed page.
 */
export function minutesLeft(screensLeft: number, columns: number, pace: number[]): number {
  if (screensLeft <= 0) return 0;
  const sorted = [...pace].sort((a, b) => a - b);
  const per = sorted.length >= 3 ? sorted[Math.floor(sorted.length / 2)] : 66 * columns;
  return Math.max(1, Math.round((screensLeft * per) / 60));
}
