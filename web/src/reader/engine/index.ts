// The page engine: shows a book in pages in the box it is given. Chapters
// are laid out by the browser itself (CSS columns) in one frame each; the
// previous and the next one are ready beside the current one, so that a new
// chapter comes as fast as a new page.
//
// The engine fills the whole box and leaves only the side margins; strips for
// titles and page numbers belong around the box. Taps are given in the box's
// pixels. See ../types.ts for the rest of the border.
import type { Engine, EngineEvents, Look, Mark, PageInfo, Target, TextRange } from "../types";
import { listen } from "./gestures";
import { geometry, pageCss } from "./look";
import { type Layout, Section, TURN_MS, Unreadable } from "./section";
import { type Book, BookSource, Missing } from "./source";

type Cause = PageInfo["cause"];

/** Neighbours are built when the reader has stopped turning for this long. */
const IDLE_MS = 250;
const RESIZE_MS = 60;

/** A page that kepubify puts in front of some books. It is in the file, but not part of the book. */
const FILLER = /(^|\/)kepubify-titlepage-dummy\.xhtml$/;

export function createEngine(box: HTMLElement, book: Book, look: Look): Engine {
  return new PageEngine(box, book, look);
}

class PageEngine implements Engine {
  /** The book without the filler page. */
  private book: Book;
  private source: BookSource;
  private look: Look;
  private layout: Layout;
  private marks: Mark[] = [];
  /** Finished chapters: the one shown and the ones beside it. */
  private ready = new Map<number, Section>();
  private building = new Map<number, Promise<Section>>();
  private cur: Section | null = null;
  /** Raised by every move to another chapter, so that an older one still loading gives up. */
  private move = 0;
  private crossing = false;
  private gone = false;
  private idleTimer = 0;
  private resizeTimer = 0;
  private slideTimer = 0;
  private lastSelection = "null";
  private observer: ResizeObserver;
  private calm = window.matchMedia("(prefers-reduced-motion: reduce)");
  private listeners: { [K in keyof EngineEvents]?: Set<(e: EngineEvents[K]) => void> } = {};

  constructor(private box: HTMLElement, whole: Book, look: Look) {
    this.book = { chapters: whole.chapters.filter((c) => !FILLER.test(c.file)), url: (f) => whole.url(f) };
    this.look = structuredClone(look);
    this.source = new BookSource(this.book);
    if (getComputedStyle(box).position === "static") box.style.position = "relative";
    box.style.overflow = "hidden";
    this.layout = this.newLayout(0);
    this.observer = new ResizeObserver(() => {
      clearTimeout(this.resizeTimer);
      this.resizeTimer = window.setTimeout(() => this.resized(), RESIZE_MS);
    });
    this.observer.observe(box);
  }

  // ---- moving ----

  goTo(t: Target): Promise<boolean> {
    return this.jump(t, "jump");
  }

  private async jump(t: Target, cause: Cause): Promise<boolean> {
    // The Kobo can name the filler page as the place of a book just begun.
    if (t.kind !== "start" && t.kind !== "range" && FILLER.test(t.file)) t = { kind: "start" };
    const file = t.kind === "start" ? this.book.chapters[0]?.file : t.kind === "range" ? t.range.file : t.file;
    const i = this.book.chapters.findIndex((c) => c.file === file);
    if (i < 0) {
      this.emit("error", { message: "This place is not in the book." });
      return false;
    }
    const s = await this.reach(i);
    if (!s) return false;
    s.fit(this.layout); // before looking for the place: it may have been built for another size
    this.show(s, s.find(t), cause, 0);
    return true;
  }

  next(): void {
    this.turn(1);
  }

  prev(): void {
    this.turn(-1);
  }

  private turn(by: 1 | -1): void {
    const cur = this.cur;
    if (!cur || this.crossing) return;
    if (cur.page + by >= 0 && cur.page + by < cur.pages) {
      this.move++; // a jump that is still loading is no longer wanted
      cur.turnTo(cur.page + by, this.slide());
      this.shown("turn");
      return;
    }
    const i = cur.index + by;
    if (i < 0 || i >= this.book.chapters.length) return;
    const ready = this.ready.get(i);
    if (ready) {
      this.move++;
      this.show(ready, by > 0 ? 0 : Infinity, "turn", by);
      return;
    }
    this.crossing = true;
    void this.reach(i)
      .then((s) => s && this.show(s, by > 0 ? 0 : Infinity, "turn", by))
      .finally(() => (this.crossing = false));
  }

  /** The chapter, once it is there; null if it cannot be had or is no longer wanted. */
  private async reach(i: number): Promise<Section | null> {
    const mine = ++this.move;
    try {
      const s = this.ready.get(i) ?? (await this.build(i));
      return mine === this.move && !this.gone ? s : null;
    } catch (e) {
      if (mine === this.move && !this.gone) {
        this.emit("error", {
          message: e instanceof Missing || !(e instanceof TypeError)
            ? "This chapter could not be opened."
            : "No connection to the server. This chapter is not loaded yet.",
        });
      }
      return null;
    }
  }

  private build(i: number): Promise<Section> {
    let p = this.building.get(i);
    if (!p) {
      p = this.open(i).finally(() => this.building.delete(i));
      this.building.set(i, p);
    }
    return p;
  }

  private async open(i: number): Promise<Section> {
    const layout = this.layout; // it may change while the chapter is on its way
    const read = async (mend: boolean): Promise<Section> => {
      const html = await this.source.document(i, layout.css, mend);
      if (this.gone) throw new Error("closed");
      return Section.open(this.box, i, html, layout, () => this.changed(s));
    };
    const s: Section = await read(false).catch((e: unknown) => {
      if (e instanceof Unreadable) return read(true);
      throw e;
    });
    if (this.gone) {
      s.destroy();
      throw new Error("closed");
    }
    s.setMarks(this.marksOf(i));
    listen(s.doc, {
      key: (e) => this.emit("key", e),
      swipe: (by) => this.emit("swipe", { by }),
      tap: (x, y) => {
        const id = s.markAt(x, y);
        if (id !== null) this.emit("mark", { id });
        else this.emit("tap", { x, y });
      },
      link: (a) => this.follow(a, s),
      select: () => s === this.cur && this.selected(),
    });
    this.ready.set(i, s);
    return s;
  }

  private show(s: Section, page: number, cause: Cause, slide: -1 | 0 | 1): void {
    const old = this.cur;
    s.fit(this.layout);
    // Infinity: the last page, known only after fitting.
    s.turnTo(Math.min(page, s.pages - 1));
    this.cur = s;
    if (old && old !== s) this.swap(old, s, slide);
    else s.frame.style.visibility = "visible";
    this.shown(cause);
  }

  /** Puts one chapter in the place of another, side by side when sliding. */
  private swap(old: Section, s: Section, slide: -1 | 0 | 1): void {
    this.settle();
    const ms = slide ? this.slide() : 0;
    const [a, b] = [old.frame.style, s.frame.style];
    const focused = document.activeElement === old.frame;
    old.doc.getSelection()?.removeAllRanges();
    b.visibility = "visible";
    if (ms) {
      const width = this.layout.geometry.width;
      b.transform = `translateX(${slide * width}px)`;
      void s.frame.offsetWidth; // start from there
      a.transition = b.transition = `transform ${ms}ms ease-out`;
      a.transform = `translateX(${-slide * width}px)`;
      b.transform = "none";
      this.slideTimer = window.setTimeout(() => this.settle(), ms + 20);
    } else this.settle();
    // Keys and VoiceOver follow to the new page.
    if (focused) s.frame.contentWindow?.focus();
  }

  /** Ends a slide: only the current chapter is to be seen, at its place. */
  private settle(): void {
    clearTimeout(this.slideTimer);
    for (const s of this.ready.values()) {
      s.frame.style.transition = "none";
      s.frame.style.transform = "none";
      s.frame.style.visibility = s === this.cur ? "visible" : "hidden";
    }
  }

  private slide(): number {
    return this.calm.matches ? 0 : TURN_MS;
  }

  private shown(cause: Cause): void {
    const s = this.cur!;
    this.emit("page", {
      file: this.book.chapters[s.index].file, firstSpan: s.firstSpan(),
      page: s.page + 1, pages: s.pages, atEnd: s.index === this.book.chapters.length - 1 && s.page === s.pages - 1,
      cause,
    });
    this.whenIdle();
  }

  // ---- the chapters beside this one ----

  private whenIdle(): void {
    clearTimeout(this.idleTimer);
    this.idleTimer = window.setTimeout(() => void this.neighbours(), IDLE_MS);
  }

  private async neighbours(): Promise<void> {
    const cur = this.cur;
    if (!cur || this.gone) return;
    for (const [i, s] of this.ready) {
      if (Math.abs(i - cur.index) <= 1) continue;
      this.ready.delete(i);
      s.destroy();
    }
    for (const i of [cur.index + 1, cur.index - 1]) {
      if (i < 0 || i >= this.book.chapters.length) continue;
      const s = this.ready.get(i);
      if (s) s.fit(this.layout);
      else await this.build(i).catch(() => {}); // the turn there tries again and says why
      if (this.gone || this.cur !== cur) return; // the next idle time goes on from there
    }
    void this.source.keepAround(cur.index);
  }

  // ---- size, look, marks ----

  private newLayout(version: number): Layout {
    const g = geometry(Math.max(1, this.box.clientWidth), Math.max(1, this.box.clientHeight), this.look);
    return { geometry: g, css: pageCss(g, this.look), version };
  }

  private resized(): void {
    const { width, height } = this.layout.geometry;
    // A box that is hidden for a moment is no new size.
    if (!this.box.clientWidth || !this.box.clientHeight) return;
    if (this.box.clientWidth !== width || this.box.clientHeight !== height) this.relayout();
  }

  setLook(look: Look): void {
    if (JSON.stringify(look) === JSON.stringify(this.look)) return;
    this.look = structuredClone(look);
    this.relayout();
  }

  private relayout(): void {
    this.layout = this.newLayout(this.layout.version + 1);
    if (!this.cur) return;
    this.settle();
    this.cur.fit(this.layout);
    this.shown("layout");
  }

  /** A late picture or font has moved the text of a chapter. */
  private changed(s: Section): void {
    const before = `${s.page}/${s.pages}`;
    s.measure();
    if (s === this.cur && before !== `${s.page}/${s.pages}`) this.shown("layout");
  }

  private marksOf(i: number): Mark[] {
    const { file } = this.book.chapters[i];
    return this.marks.filter((m) => m.range.file === file);
  }

  setMarks(marks: Mark[]): void {
    this.marks = structuredClone(marks);
    for (const [i, s] of this.ready) s.setMarks(this.marksOf(i));
  }

  // ---- selection and links ----

  anchorPage(id: string): number | null {
    const screen = this.cur?.screenOfAnchor(id);
    return screen === undefined || screen === null ? null : screen + 1;
  }

  selection(): (TextRange & { text: string }) | null {
    const s = this.cur?.selection();
    return s ? { file: this.book.chapters[this.cur!.index].file, ...s } : null;
  }

  clearSelection(): void {
    this.cur?.doc.getSelection()?.removeAllRanges();
  }

  private selected(): void {
    const now = JSON.stringify(this.selection());
    if (now === this.lastSelection) return;
    this.lastSelection = now;
    this.emit("select", undefined);
  }

  private follow(a: Element, s: Section): void {
    const href = a.getAttribute("href") ?? a.getAttributeNS("http://www.w3.org/1999/xlink", "href");
    let url: URL;
    try {
      url = new URL(href ?? "", s.doc.baseURI);
    } catch {
      return;
    }
    const id = decode(url.hash.slice(1));
    url.hash = "";
    const i = this.source.addresses.indexOf(url.href);
    if (i >= 0) {
      void this.jump({ kind: "href", file: this.book.chapters[i].file, ...(id && { id }) }, "link");
    } else if (/^(https?|mailto|tel):$/.test(url.protocol)) {
      this.emit("link", { url: new URL(href!, s.doc.baseURI).href });
    }
  }

  // ---- events ----

  on<K extends keyof EngineEvents>(k: K, f: (e: EngineEvents[K]) => void): () => void {
    const set = (this.listeners[k] ??= new Set() as never) as Set<(e: EngineEvents[K]) => void>;
    set.add(f);
    return () => set.delete(f);
  }

  private emit<K extends keyof EngineEvents>(k: K, e: EngineEvents[K]): void {
    if (this.gone) return;
    for (const f of [...((this.listeners[k] as Set<(e: EngineEvents[K]) => void> | undefined) ?? [])]) f(e);
  }

  destroy(): void {
    this.gone = true;
    this.observer.disconnect();
    for (const t of [this.idleTimer, this.resizeTimer, this.slideTimer]) clearTimeout(t);
    this.source.destroy();
    for (const s of this.ready.values()) s.destroy();
    this.ready.clear();
    this.cur = null;
  }
}

function decode(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}
