// The text of the open book: fetches chapters and their style sheets, and
// keeps as much of the book as fits, so that reading goes on when the
// connection is gone for a while.
import { importsIn, prepare, prepareSheet, sheetsIn } from "./prepare";

export interface Chapter { file: string; mediaType: string; size: number }
export interface Book { chapters: Chapter[]; url(file: string): string }

/** How much text is kept, in characters. */
const KEEP = 10 * 1024 * 1024;
const RETRY_MIN = 2_000;
const RETRY_MAX = 60_000;

/** The server answered, but not with the file: asking again will not help. */
export class Missing extends Error {}

export class BookSource {
  /** Absolute address of every chapter, by index. */
  readonly addresses: string[];
  private kept = new Map<number, string>();
  private size = 0;
  private asked = new Map<number, Promise<string>>();
  private sheets = new Map<string, string>();
  private askedSheets = new Map<string, Promise<void>>();
  private center = 0;
  private filling = false;
  private missing = new Set<number>();
  private stop = new AbortController();
  private wake: (() => void) | null = null;

  constructor(private book: Book, private limit = KEEP) {
    this.addresses = book.chapters.map((c) => new URL(book.url(c.file), location.href).href);
    window.addEventListener("online", this.online);
  }

  /** The document of a chapter, ready for a frame (`mend`: see prepare). */
  async document(i: number, look: string, mend = false): Promise<string> {
    const text = await this.text(i);
    await this.sheetsOf(text, this.addresses[i]);
    return prepare(text, this.addresses[i], this.sheets, look, mend);
  }

  has(i: number): boolean {
    return this.kept.has(i);
  }

  /** Fetches the rest of the book, one chapter at a time, from chapter `i` on. */
  async keepAround(i: number): Promise<void> {
    this.center = i;
    if (this.filling) return;
    this.filling = true;
    let pause = RETRY_MIN;
    while (!this.stop.signal.aborted) {
      const next = this.nextToKeep();
      if (next === null) break;
      try {
        await this.sheetsOf(await this.text(next), this.addresses[next]);
        pause = RETRY_MIN;
      } catch (e) {
        if (e instanceof Missing) this.missing.add(next);
        else {
          await this.rest(pause);
          pause = Math.min(RETRY_MAX, pause * 2);
        }
      }
    }
    this.filling = false;
  }

  destroy(): void {
    this.stop.abort();
    window.removeEventListener("online", this.online);
    this.wake?.();
    this.kept.clear();
    this.sheets.clear();
  }

  private online = () => this.wake?.();

  private rest(ms: number): Promise<void> {
    return new Promise((done) => {
      const t = setTimeout(() => this.wake?.(), ms);
      this.wake = () => {
        clearTimeout(t);
        this.wake = null;
        done();
      };
    });
  }

  /** What comes later in the book is more useful than what came before. */
  private far(i: number): number {
    return i >= this.center ? i - this.center : this.book.chapters.length + this.center - i;
  }

  private nextToKeep(): number | null {
    const n = this.book.chapters.length;
    for (let d = 0; d < n; d++) {
      const i = d < n - this.center ? this.center + d : n - 1 - d;
      if (this.kept.has(i) || this.missing.has(i)) continue;
      // Room can be made by dropping chapters that are farther away.
      let room = this.limit - this.size;
      for (const [k, t] of this.kept) if (this.far(k) > this.far(i)) room += t.length;
      return this.book.chapters[i].size <= room ? i : null;
    }
    return null;
  }

  private keep(i: number, text: string): void {
    if (this.kept.has(i) || this.stop.signal.aborted) return;
    this.kept.set(i, text);
    this.size += text.length;
    while (this.size > this.limit && this.kept.size > 1) {
      const last = [...this.kept.keys()].filter((k) => k !== i).reduce((a, b) => (this.far(b) > this.far(a) ? b : a));
      this.size -= this.kept.get(last)!.length;
      this.kept.delete(last);
    }
  }

  private text(i: number): Promise<string> {
    const kept = this.kept.get(i);
    if (kept !== undefined) return Promise.resolve(kept);
    let p = this.asked.get(i);
    if (!p) {
      p = this.fetch(this.addresses[i])
        .then((t) => {
          this.keep(i, t);
          return t;
        })
        .finally(() => this.asked.delete(i));
      this.asked.set(i, p);
    }
    return p;
  }

  private async sheetsOf(text: string, address: string): Promise<void> {
    await Promise.all(sheetsIn(text, address).map((u) => this.sheet(u)));
  }

  /** Gets a style sheet. Without a connection it stays unknown, for the next try. */
  private sheet(url: string): Promise<void> {
    if (this.sheets.has(url)) return Promise.resolve();
    let p = this.askedSheets.get(url);
    if (!p) {
      p = this.loadSheet(url, []).catch(() => {}).finally(() => this.askedSheets.delete(url));
      this.askedSheets.set(url, p);
    }
    return p;
  }

  /** `within`: the sheets that bring this one in; one of them again would never end. */
  private async loadSheet(url: string, within: string[]): Promise<void> {
    if (this.sheets.has(url) || within.includes(url)) return;
    let css: string;
    try {
      css = await this.fetch(url);
    } catch (e) {
      if (!(e instanceof Missing)) throw e;
      css = "";
    }
    for (const u of importsIn(css, url)) await this.loadSheet(u, [...within, url]);
    this.sheets.set(url, prepareSheet(css, url, this.sheets));
  }

  private async fetch(url: string): Promise<string> {
    const r = await fetch(url, { signal: this.stop.signal });
    if (r.ok) return r.text();
    if (r.status >= 500) throw new Error(`HTTP ${r.status}`);
    throw new Missing(`HTTP ${r.status}`);
  }
}
