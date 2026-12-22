// One chapter in a frame, laid out in pages: which page a sentence is on,
// which sentence a page starts with, turning, and marks in the text.
import type { Mark, Target, TextRange } from "../types";
import type { Geometry } from "./look";
import { LOOK_ID } from "./prepare";
import { charRange, firstWhere, SENTENCE, toRange, toSpots } from "./text";

/** Where the reader is, kept when the page size or the text size changes. */
type Anchor = { unit: number; char: number } | { share: number };
type Unit = Element | Text;

export interface Layout { geometry: Geometry; css: string; version: number }

export const TURN_MS = 180;
/** Pictures and fonts that take longer than this come in later. */
const PICTURES_MS = 1000;
const FONTS_MS = 300;
const OPEN_MS = 15_000;

const wait = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));
const isPicture = (n: Node) => n.nodeType === 1 && /^(img|svg|image|video|canvas|hr|object|table)$/i.test((n as Element).localName);
const seen = (r: DOMRect) => r.width > 0 || r.height > 0;

/** The chapter is not well-formed; mended it may be. */
export class Unreadable extends Error {}

export class Section {
  /** Screens in this chapter. */
  pages = 1;
  /** The screen shown, from 0. */
  page = 0;
  readonly spans: Element[];
  /** What places are measured with: the sentences, or in a book without them its pieces of text. */
  private readonly units: Unit[];
  private anchor: Anchor = { share: 0 };
  private g!: Geometry;
  private version = -1;
  private readonly style: HTMLStyleElement;
  private broken = new Set<Element>();
  private brokenTimer = 0;
  private brokenPause = 3000;
  private changeTimer = 0;
  private gone = false;

  /** `changed` is called when a late picture or font has moved the text. */
  private constructor(
    readonly index: number, readonly frame: HTMLIFrameElement, readonly doc: Document,
    layout: Layout, private changed: () => void,
  ) {
    this.spans = [...doc.getElementsByClassName(SENTENCE)].filter((e) => e.id);
    this.units = this.spans.length ? this.spans : textPieces(doc);
    this.style = doc.getElementById(LOOK_ID) as unknown as HTMLStyleElement;
    for (const img of doc.querySelectorAll('img[loading="lazy"]')) img.setAttribute("loading", "eager");
    // Cover pages often stretch their picture to the page. It keeps its shape here.
    for (const svg of doc.querySelectorAll('svg[preserveAspectRatio="none"]')) {
      if (svg.querySelector("image")) svg.setAttribute("preserveAspectRatio", "xMidYMid meet");
    }
    this.fit(layout, true);
  }

  static async open(box: HTMLElement, index: number, html: string, layout: Layout, changed: () => void): Promise<Section> {
    const frame = document.createElement("iframe");
    frame.title = "Book page";
    const { width, height } = layout.geometry;
    frame.style.cssText = `position:absolute;left:0;top:0;border:0;display:block;visibility:hidden;width:${width}px;height:${height}px`;
    const address = URL.createObjectURL(new Blob([html], { type: "application/xhtml+xml;charset=utf-8" }));
    const loaded = new Promise<void>((r) => frame.addEventListener("load", () => r(), { once: true }));
    frame.src = address;
    box.append(frame);
    try {
      const doc = await parsed(frame, address);
      if (doc.getElementsByTagName("parsererror").length || !doc.body) throw new Unreadable();
      const section = new Section(index, frame, doc, layout, changed);
      await Promise.race([loaded, wait(PICTURES_MS)]);
      // Asking for the layout made the browser ask for the fonts.
      if (doc.fonts?.status === "loading") await Promise.race([doc.fonts.ready, wait(FONTS_MS)]);
      section.watch();
      section.measure();
      return section;
    } catch (e) {
      frame.remove();
      throw e;
    } finally {
      URL.revokeObjectURL(address);
    }
  }

  destroy(): void {
    this.gone = true;
    clearTimeout(this.brokenTimer);
    clearTimeout(this.changeTimer);
    window.removeEventListener("online", this.retryPictures);
    this.frame.remove();
  }

  // ---- layout ----

  /** Brings the chapter to a layout; the sentence that was on the page stays on it. */
  fit(layout: Layout, first = false): void {
    if (layout.version === this.version) return;
    this.version = layout.version;
    this.g = layout.geometry;
    this.frame.style.width = `${this.g.width}px`;
    this.frame.style.height = `${this.g.height}px`;
    if (first) return; // the document came with this style sheet
    this.style.textContent = layout.css;
    this.measure();
  }

  /** Counts the pages again and goes back to the place. */
  measure(): void {
    this.pages = Math.max(1, (this.lastScreen() ?? 0) + 1);
    this.move(this.screenOf(this.anchor), 0);
  }

  /** Goes to a screen. The place is where this screen starts. */
  turnTo(page: number, slide = 0): void {
    this.move(page, slide);
    this.anchor = this.anchorOf(this.page);
  }

  private move(page: number, slide: number): void {
    this.page = Math.min(this.pages - 1, Math.max(0, page));
    const s = this.doc.body.style;
    s.transition = slide ? `transform ${slide}ms ease-out` : "none";
    s.transform = `translateX(${-this.page * this.g.step}px)`;
  }

  // ---- where things are ----

  /** The screen of a box, also in the middle of a turn. */
  private screen(r: DOMRect): number {
    const x = r.left - this.doc.body.getBoundingClientRect().left - this.g.pad;
    const column = Math.floor((x + this.g.gap / 2) / (this.g.column + this.g.gap));
    return Math.max(0, Math.floor(column / this.g.columns));
  }

  private boxes(u: Node): DOMRect[] {
    if (u.nodeType === 1) return [...(u as Element).getClientRects()].filter(seen);
    const r = this.doc.createRange();
    r.selectNodeContents(u);
    return [...r.getClientRects()].filter(seen);
  }

  /** null: not shown (or empty), so it is on no page. */
  private startOf(u: Node): number | null {
    const b = this.boxes(u);
    return b.length ? this.screen(b[0]) : null;
  }

  private endOf(u: Node): number | null {
    const b = this.boxes(u);
    return b.length ? this.screen(b[b.length - 1]) : null;
  }

  private screenOfChar(u: Node, char: number): number | null {
    if (!char) return this.startOf(u);
    const b = [...charRange(u, char, char + 1).getClientRects()].filter(seen);
    return b.length ? this.screen(b[0]) : this.startOf(u);
  }

  private lastScreen(): number | null {
    const walker = this.doc.createTreeWalker(this.doc.body, 5 /* elements and text */);
    let n: Node = this.doc.body;
    while (walker.lastChild()) n = walker.currentNode;
    for (let at: Node | null = n; at && at !== this.doc.body; at = walker.previousNode()) {
      if (at.nodeType === 3 ? !(at as Text).data.trim() : !isPicture(at)) continue;
      const s = this.endOf(at);
      if (s !== null) return s;
    }
    return null;
  }

  /** The first unit that starts on this screen or later (found by halving). */
  private firstFrom(page: number): number {
    const n = this.units.length;
    let i = firstWhere(n, (k) => {
      // Units that are not shown count like the next one that is.
      for (; k < n; k++) {
        const s = this.startOf(this.units[k]);
        if (s !== null) return s >= page;
      }
      return true;
    });
    while (i < n && this.startOf(this.units[i]) === null) i++;
    return i;
  }

  private shownBefore(i: number): number {
    do i--;
    while (i >= 0 && this.startOf(this.units[i]) === null);
    return i;
  }

  private anchorOf(page: number): Anchor {
    if (page === 0) return { share: 0 };
    const i = this.firstFrom(page);
    if (i < this.units.length && this.startOf(this.units[i]) === page) return { unit: i, char: 0 };
    // One long sentence fills the page: the place is inside it.
    const k = this.shownBefore(i);
    if (k >= 0 && this.endOf(this.units[k])! >= page) {
      const n = this.units[k].textContent!.length;
      return { unit: k, char: Math.min(n - 1, firstWhere(n, (c) => (this.screenOfChar(this.units[k], c) ?? 0) >= page)) };
    }
    return { share: page / this.pages };
  }

  private screenOf(a: Anchor): number {
    if ("share" in a) return this.screenOfShare(a.share);
    return this.screenOfChar(this.units[a.unit], a.char) ?? 0;
  }

  private screenOfShare(share: number): number {
    // 1e-6: 3/7 of 7 pages is page 3, whatever the rounding says.
    return Math.min(this.pages - 1, Math.max(0, Math.floor(share * this.pages + 1e-6)));
  }

  /**
   * The sentence to report for the page shown: the first that starts on it,
   * else the one that covers it. Going there opens this page again (or the
   * one where that long sentence starts). null: there is none.
   */
  firstSpan(): string | null {
    if (!this.spans.length) return null;
    const own = (i: number) => this.doc.getElementById(this.spans[i].id) === this.spans[i];
    const from = this.firstFrom(this.page);
    // An id that is there twice means its first place, so it cannot say this one.
    for (let i = from; i < this.spans.length; i++) {
      const s = this.startOf(this.spans[i]);
      if (s !== null && s > this.page) break;
      if (s !== null && own(i)) return this.spans[i].id;
    }
    for (let i = this.shownBefore(from); i >= 0; i = this.shownBefore(i)) if (own(i)) return this.spans[i].id;
    return null;
  }

  /** The screen a target is on; the chapter's start if it is not in here. */
  find(t: Target): number {
    switch (t.kind) {
      case "start":
        return 0;
      case "place": {
        const i = this.unitOf(t.span);
        if (i < 0) return this.screenOfShare(t.share ?? 0);
        return t.from === "kobo" ? this.screenOfKoboPlace(i) : this.screenOfUnit(i);
      }
      case "range": {
        const i = this.unitOf(t.range.start.span);
        return i < 0 ? 0 : (this.screenOfChar(this.units[i], t.range.start.char) ?? this.screenOfUnit(i));
      }
      case "href": {
        const e = t.id ? (this.doc.getElementById(t.id) ?? this.doc.getElementsByName(t.id)[0]) : null;
        return e ? this.screenOfElement(e) : 0;
      }
    }
  }

  /** The screen an anchor is on; null if this chapter has no such. */
  screenOfAnchor(id: string): number | null {
    const e = this.doc.getElementById(id) ?? this.doc.getElementsByName(id)[0];
    return e ? this.screenOfElement(e) : null;
  }

  private unitOf(id: string): number {
    const e = id ? this.doc.getElementById(id) : null;
    return e ? this.spans.indexOf(e) : -1;
  }

  /** Of a unit that is not shown: the next one that is. */
  private screenOfUnit(i: number): number {
    for (let k = i; k < this.units.length; k++) {
      const s = this.startOf(this.units[k]);
      if (s !== null) return s;
    }
    return this.pages - 1;
  }

  /**
   * The Kobo does not store the sentence at the top of its page but the one
   * after it (seen on every page checked). So the page to open is the one
   * with the end of the sentence before the stored one: a few lines may come
   * twice, but none is missed. This is the only place that knows about it.
   */
  private screenOfKoboPlace(i: number): number {
    const k = this.shownBefore(i);
    return k < 0 ? 0 : this.endOf(this.units[k])!;
  }

  private screenOfElement(e: Element): number {
    if (e.textContent!.trim() || isPicture(e) || e.querySelector("img,svg")) {
      const s = this.startOf(e);
      if (s !== null) return s;
    }
    // An empty anchor may hang at the end of the page before: what follows it counts.
    const i = firstWhere(this.units.length, (k) => !!(e.compareDocumentPosition(this.units[k]) & 4 /* following */));
    return i < this.units.length ? this.screenOfUnit(i) : (this.startOf(e) ?? this.pages - 1);
  }

  // ---- marks and selection ----

  private marks: { id: string; range: Range; length: number }[] = [];

  setMarks(marks: Mark[]): void {
    const by: Record<Mark["style"], Range[]> = { highlight: [], note: [], hit: [] };
    this.marks = [];
    for (const m of marks) {
      const range = toRange(this.doc, m.range);
      if (!range) continue;
      by[m.style].push(range);
      // A search hit is only a sign; a tap on it means the page.
      if (m.style !== "hit") this.marks.push({ id: m.id, range, length: range.toString().length });
    }
    const win = this.frame.contentWindow as (Window & typeof globalThis) | null;
    if (!win?.CSS?.highlights || !win.Highlight) return; // Safari before 17.2
    (["highlight", "note", "hit"] as const).forEach((style, priority) => {
      const h = new win.Highlight(...by[style]);
      h.priority = priority;
      win.CSS.highlights.set(`bs-${style}`, h);
    });
  }

  /** The highlight at a point of the frame; of several the shortest. */
  markAt(x: number, y: number): string | null {
    const caret = this.doc.caretRangeFromPoint?.(x, y);
    if (!caret) return null;
    const hits = this.marks.filter(
      (m) =>
        m.range.isPointInRange(caret.startContainer, caret.startOffset) &&
        // The nearest letter can be far from the point, in a margin for example.
        [...m.range.getClientRects()].some((b) => x >= b.left - 2 && x <= b.right + 2 && y >= b.top - 4 && y <= b.bottom + 4),
    );
    return hits.sort((a, b) => a.length - b.length)[0]?.id ?? null;
  }

  selection(): (Pick<TextRange, "start" | "end"> & { text: string }) | null {
    const s = this.doc.getSelection();
    if (!s?.rangeCount || s.isCollapsed) return null;
    const spots = toSpots(s.getRangeAt(0), this.spans);
    const text = s.toString().trim();
    return spots && text ? { ...spots, text } : null;
  }

  // ---- pictures and fonts that come late ----

  private watch(): void {
    this.doc.addEventListener("load", (e) => {
      if (isPicture(e.target as Node)) {
        this.broken.delete(e.target as Element);
        this.moved();
      }
    }, true);
    this.doc.addEventListener("error", (e) => {
      if (isPicture(e.target as Node)) this.lost(e.target as Element);
    }, true);
    this.doc.fonts?.addEventListener("loadingdone", () => this.moved());
    window.addEventListener("online", this.retryPictures);
    for (const img of this.doc.images) if (img.src && img.complete && !img.naturalWidth) this.lost(img);
  }

  private moved(): void {
    clearTimeout(this.changeTimer);
    this.changeTimer = window.setTimeout(() => !this.gone && this.changed(), 50);
  }

  private lost(e: Element): void {
    this.broken.add(e);
    clearTimeout(this.brokenTimer);
    this.brokenTimer = window.setTimeout(this.retryPictures, this.brokenPause);
  }

  /** Loads missing pictures again once the server answers. */
  private retryPictures = async () => {
    clearTimeout(this.brokenTimer);
    this.brokenPause = Math.min(60_000, this.brokenPause * 2);
    for (const e of [...this.broken]) {
      const svg = e.localName === "image" ? (e as SVGImageElement).href.baseVal : null;
      const address = svg === null ? (e as HTMLImageElement).src : new URL(svg, this.doc.baseURI).href;
      try {
        const r = await fetch(address);
        if (this.gone) return;
        if (r.status >= 500) throw new Error();
        this.broken.delete(e);
        if (!r.ok) continue; // the book has no such picture
        if (svg === null) (e as HTMLImageElement).src = address;
        else (e as SVGImageElement).href.baseVal = address;
        this.brokenPause = 3000;
      } catch {
        if (!this.gone) this.brokenTimer = window.setTimeout(this.retryPictures, this.brokenPause);
        return;
      }
    }
  };
}

/** Waits until the frame has read the document; pictures may still be on their way. */
async function parsed(frame: HTMLIFrameElement, address: string): Promise<Document> {
  const end = Date.now() + OPEN_MS;
  while (Date.now() < end) {
    const d = frame.contentDocument;
    if (d && d.URL === address && d.readyState !== "loading") return d;
    if (!frame.isConnected) break;
    await wait(4);
  }
  throw new Error("the chapter did not open");
}

function textPieces(doc: Document): Unit[] {
  const walker = doc.createTreeWalker(doc.body, 5);
  const out: Unit[] = [];
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    if (n.nodeType === 3 ? (n as Text).data.trim() : /^(img|svg)$/.test((n as Element).localName)) out.push(n as Unit);
  }
  return out;
}
