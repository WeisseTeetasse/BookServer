// The page engine of the web reader (src/reader/engine) in WebKit, on the
// sizes of a Mac, an iPhone and an iPad, with a made-up book. What is on the
// page is always read from the page itself (which sentences lie inside the
// box), never taken from the engine.
import { devices, expect, test, type Page } from "@playwright/test";
import type { Engine, EngineEvents, Look, Mark, PageInfo, Target } from "../src/reader/types";
import { BIG_WORDS, type BookServer, CHAPTERS, LONG, sentence, sentencesOf, serveBook } from "./engine-book";

const T = "OEBPS/Text/";
const ONE = `${T}one.xhtml`;
const TWO = `${T}ch two.xhtml`;
const THREE = `${T}three.xml`;
const PLAIN = `${T}plain.xhtml`;
const PICTURES = `${T}pictures.xhtml`;
const BROKEN = `${T}broken.html`;

const LOOK: Look = {
  font: null, size: 19, lineHeight: 1.6, margin: "normal", columns: 2,
  colors: { page: "#fffdf9", ink: "#2b2a26", accent: "#2f4a3a", highlight: "#ffe28a", hit: "#bfe0c9", selection: "#cfe0d5" },
};

interface Shown { text: string; id: string; starts: boolean; ends: boolean }

declare global {
  interface Window {
    E: Engine;
    log: { [K in keyof EngineEvents]: EngineEvents[K][] };
    BAD?: string;
    Reader: { createEngine: typeof import("../src/reader/engine/index").createEngine };
    /** The frame on screen. */
    leaf(): HTMLIFrameElement;
    /** The pieces of text that lie at least partly inside the box, in order. */
    shown(): Shown[];
  }
}

let server: BookServer;
test.beforeEach(async () => {
  server = await serveBook();
});
test.afterEach(async () => {
  await server.stop().catch(() => {});
});

async function open(page: Page, look: Partial<Look> = {}, chapters = CHAPTERS) {
  page.on("pageerror", (e) => {
    throw e;
  });
  await page.goto(server.origin);
  await page.evaluate(
    ({ look, chapters }) => {
      window.log = { page: [], select: [], tap: [], mark: [], link: [], error: [], key: [], swipe: [] };
      window.E = window.Reader.createEngine(document.getElementById("box")!, {
        chapters, url: (f) => `/book/${f.split("/").map(encodeURIComponent).join("/")}`,
      }, look);
      for (const k of Object.keys(window.log) as (keyof EngineEvents)[]) window.E.on(k, (e) => (window.log[k] as unknown[]).push(e));
      window.leaf = () => [...document.querySelectorAll("iframe")].find((f) => f.style.visibility === "visible")!;
      window.shown = () => {
        const doc = window.leaf().contentDocument!;
        const [w, h] = [window.leaf().clientWidth, window.leaf().clientHeight];
        const inside = (r: DOMRect) => r.right > 1 && r.left < w - 1 && r.bottom > 1 && r.top < h - 1;
        const spans = [...doc.querySelectorAll(".koboSpan")];
        return (spans.length ? spans : [...doc.querySelectorAll("p,img")]).flatMap((e) => {
          const boxes = [...e.getClientRects()].filter((r) => r.width > 0 && r.height > 0);
          if (!boxes.some(inside)) return [];
          return [{ text: e.textContent!.trim(), id: e.id, starts: inside(boxes[0]), ends: inside(boxes.at(-1)!) }];
        });
      };
    },
    { look: { ...LOOK, ...look }, chapters },
  );
}

const go = (page: Page, t: Target) => page.evaluate((t) => window.E.goTo(t), t);
const info = (page: Page) => page.evaluate(() => window.log.page.at(-1)!);
const shown = (page: Page) => page.evaluate(() => window.shown());
/** Until a slide has ended: the text stands still. */
async function still(page: Page) {
  await page.waitForTimeout(230);
}
async function turn(page: Page, by: 1 | -1 = 1): Promise<PageInfo> {
  const n = await page.evaluate(() => window.log.page.length);
  await page.evaluate((by) => (by > 0 ? window.E.next() : window.E.prev()), by);
  await page.waitForFunction((n) => window.log.page.length > n, n);
  await still(page);
  return info(page);
}
/** The chapters on both sides are built and the whole book is in memory. */
async function settled(page: Page, chapters = CHAPTERS) {
  await expect.poll(() => chapters.every((c) => server.asked.includes(c.file))).toBe(true);
  await page.waitForTimeout(200);
}

const SIZES = [
  { name: "Mac", columns: 2 as const, options: { viewport: { width: 1372, height: 800 } } },
  { name: "Mac, odd width", columns: 2 as const, options: { viewport: { width: 1371, height: 801 } } },
  { name: "iPhone", columns: 1 as const, options: phone("iPhone 15") },
  { name: "iPad", columns: 1 as const, options: phone("iPad Pro 11") },
];
/** Playwright's device, without the browser choice (it cannot change inside a file). */
function phone(name: string) {
  const { defaultBrowserType: _, ...d } = devices[name];
  return d;
}

for (const { name, columns, options } of SIZES) {
  test.describe(name, () => {
    test.use(options);

    test("reading a chapter from start to end shows every sentence once and says where one is", async ({ page }) => {
      await open(page, { columns });
      await go(page, { kind: "href", file: ONE });
      const read: string[] = [];
      const pages: PageInfo[] = [];
      for (;;) {
        const i = await info(page);
        if (i.file !== ONE) break;
        pages.push(i);
        const s = await shown(page);
        expect(s.length, `screen ${i.page} is not empty`).toBeGreaterThan(0);
        // The reported sentence is the first that starts here, or the one that covers the page.
        expect(i.firstSpan).toBe((s.find((x) => x.starts) ?? s[0]).id);
        for (const x of s) if (x.starts) read.push(x.text);
        expect(i.page).toBe(pages.length);
        await turn(page);
      }
      const last = pages.at(-1)!;
      expect(last.page).toBe(last.pages);
      expect(pages.every((p) => p.pages === last.pages && !p.atEnd)).toBe(true);
      const body = read.filter((t) => /^One \d/.test(t));
      expect(body).toEqual([...sentencesOf("One", 3, 40), ...sentencesOf("One", 43, 60), ...sentencesOf("One", 62, 80)]);
      expect(read.filter((t) => t === LONG)).toHaveLength(1);
      // The long sentence really covers whole screens, and going on never stops in it.
      expect(pages.filter((p) => p.firstSpan === "kobo.42.1").length).toBeGreaterThan(columns === 2 ? 1 : 2);

      // Back over the chapter's start: its last screen, the same as before.
      expect((await info(page)).file).toBe(TWO);
      const back = await turn(page, -1);
      expect(back).toEqual({ ...last, cause: "turn" });
      expect((await shown(page)).at(-1)!.text).toBe(sentence("One", 80, 3).trim());
    });

    test("places survive turning the device, and coming back gives the same page", async ({ page }) => {
      await open(page, { columns });
      await go(page, { kind: "place", file: ONE, span: "kobo.33.2", from: "web" });
      await turn(page);
      const before = await info(page);
      const size = page.viewportSize()!;
      const resize = async (width: number, height: number) => {
        const n = await page.evaluate(() => window.log.page.length);
        await page.setViewportSize({ width, height });
        await expect.poll(() => page.evaluate(() => window.log.page.length)).toBe(n + 1);
      };
      await resize(size.height, size.width);
      expect((await shown(page)).filter((s) => s.starts).map((s) => s.id)).toContain(before.firstSpan);
      await resize(size.width, size.height);
      expect(await info(page)).toEqual({ ...before, cause: "layout" });
    });

    test("a place from the web opens its page; one from the Kobo the end of the sentence before it", async ({ page }) => {
      await open(page, { columns });
      // Every page of a chapter, opened from what it reported itself.
      const pages: { at: PageInfo; on: Shown[] }[] = [];
      for (await go(page, { kind: "href", file: TWO }); ; await turn(page)) {
        const at = await info(page);
        if (at.file !== TWO) break;
        pages.push({ at, on: await shown(page) });
      }
      let fresh = 0;
      for (const { at, on } of pages) {
        await go(page, { kind: "place", file: TWO, span: at.firstSpan!, from: "web" });
        expect(await info(page)).toEqual({ ...at, cause: "jump" });
        // The Kobo names the sentence after the one at its top.
        const starts = on.filter((s) => s.starts);
        if (starts.length > 1) {
          await go(page, { kind: "place", file: TWO, span: starts[1].id, from: "kobo" });
          expect((await info(page)).page).toBe(at.page);
        }
        // A page that begins with a new sentence: the one before ends on the page before, and that is the one to open.
        const before = on[0].starts && at.page > 1;
        if (before) fresh++;
        await go(page, { kind: "place", file: TWO, span: starts[0].id, from: "kobo" });
        expect((await info(page)).page).toBe(before ? at.page - 1 : at.page);
      }
      expect(fresh, "pages that begin with a new sentence").toBeGreaterThan(0);
      await go(page, { kind: "place", file: TWO, span: "kobo.999.1", from: "kobo" });
      expect((await info(page)).page).toBe(1);
    });

    test("a cover much taller than the page fits on it", async ({ page }) => {
      await open(page, { columns });
      await go(page, { kind: "start" });
      expect(await info(page)).toMatchObject({ firstSpan: null, page: 1, pages: 1 });
      const box = await page.evaluate(() => {
        const r = window.leaf().contentDocument!.querySelector("img")!.getBoundingClientRect();
        return { top: r.top, left: r.left, right: r.right, bottom: r.bottom, w: r.width, h: r.height };
      });
      const { width, height } = page.viewportSize()!;
      expect(box.h).toBeGreaterThan(height * 0.5);
      expect(box.top).toBeGreaterThanOrEqual(0);
      expect(box.bottom).toBeLessThanOrEqual(height);
      expect(box.left).toBeGreaterThan(0);
      expect(box.right).toBeLessThan(width);
    });
  });
}

test.describe("places and layout", () => {
  test.use({ viewport: { width: 1372, height: 800 } });

  test("two pages stand side by side with the same margins on every screen", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: TWO });
    const edges = () =>
      page.evaluate(() => {
        const x = new Set<number>();
        for (const p of window.leaf().contentDocument!.querySelectorAll("p")) {
          for (const r of p.getClientRects()) if (r.right > 0 && r.left < innerWidth) x.add(Math.round(r.left)).add(Math.round(r.right));
        }
        return [...x].sort((a, b) => a - b);
      });
    const first = await edges();
    // 6.2 % of 1372 is 85; the inner margins are as wide as the outer ones.
    expect(first).toEqual([85, 601, 771, 1287]);
    for (let i = 0; i < 3; i++) {
      await turn(page);
      expect(await edges()).toEqual(first);
    }
    await page.evaluate((l) => window.E.setLook(l), { ...LOOK, columns: 1 as const, margin: "wide" as const });
    // One page in a wide window: lines of at most 32 em (wide margins) at 19 px, in the middle.
    expect(await edges()).toEqual([382, 990]);
  });

  test("another text size keeps the sentence, also over many changes", async ({ page }) => {
    await open(page);
    await go(page, { kind: "place", file: ONE, span: "kobo.33.1", from: "web" });
    await turn(page);
    const before = await info(page);
    for (const size of [26, 14, 30, 22]) {
      await page.evaluate((l) => window.E.setLook(l), { ...LOOK, size });
      expect((await shown(page)).filter((s) => s.starts).map((s) => s.id)).toContain(before.firstSpan);
    }
    expect((await info(page)).pages).toBeGreaterThan(before.pages);
    await page.evaluate((l) => window.E.setLook(l), LOOK);
    expect(await info(page)).toEqual({ ...before, cause: "layout" });
  });

  test("inside a sentence longer than the page, another text size keeps the words", async ({ page }) => {
    await open(page, { columns: 1 });
    await go(page, { kind: "place", file: ONE, span: "kobo.42.1", from: "web" });
    await turn(page);
    await turn(page);
    /** Offset of the first letter of the long sentence that is on the page. */
    const top = () =>
      page.evaluate(() => {
        const t = window.leaf().contentDocument!.getElementById("kobo.42.1")!.firstChild as Text;
        const r = t.ownerDocument.createRange();
        const on: number[] = [];
        for (let i = 0; i < t.length; i++) {
          r.setStart(t, i);
          r.setEnd(t, i + 1);
          const b = r.getBoundingClientRect();
          if (b.width && b.left >= 0 && b.right <= innerWidth) on.push(i);
        }
        return { from: on[0], to: on.at(-1)! };
      });
    const before = await top();
    expect(before.from).toBeGreaterThan(500);
    await page.evaluate((l) => window.E.setLook(l), { ...LOOK, columns: 1 as const, size: 24 });
    const after = await top();
    expect(after.from).toBeLessThanOrEqual(before.from);
    expect(after.to).toBeGreaterThan(before.from);
    await page.evaluate((l) => window.E.setLook(l), { ...LOOK, columns: 1 as const });
    expect(await top()).toEqual(before);
  });

  test("the look reaches the text, the book's own styles stay", async ({ page }) => {
    await open(page, { font: "Courier", size: 20, lineHeight: 1.8 });
    await go(page, { kind: "place", file: ONE, span: "kobo.41.1", from: "web" });
    const style = (sel: string) =>
      page.evaluate((sel) => {
        const c = getComputedStyle(window.leaf().contentDocument!.querySelector(sel)!);
        return { size: c.fontSize, line: c.lineHeight, color: c.color, font: c.fontFamily.split(",")[0], indent: c.textIndent };
      }, sel);
    // 12pt is 16px, the usual size: it follows the reader's size. The indent comes from an imported sheet.
    expect(await style(".fixed")).toEqual({ size: "20px", line: "36px", color: "rgb(43, 42, 38)", font: "Courier", indent: "17px" });
    expect((await style("a[href]")).color).toBe("rgb(47, 74, 58)");
    await page.evaluate((l) => window.E.setLook(l), { ...LOOK, size: 15, colors: { ...LOOK.colors, page: "#1f1e1b", ink: "#cdc6b8" } });
    expect(await style(".fixed")).toMatchObject({ size: "15px", line: "24px", color: "rgb(205, 198, 184)" });
    expect(await page.evaluate(() => getComputedStyle(window.leaf().contentDocument!.documentElement).backgroundColor)).toBe("rgb(31, 30, 27)");
  });

  test("a chapter without sentence ids keeps its place by its share", async ({ page }) => {
    await open(page, { columns: 1 });
    await go(page, { kind: "href", file: PLAIN });
    await turn(page);
    await turn(page);
    const at = await info(page);
    expect(at).toMatchObject({ firstSpan: null, page: 3 });
    const top = (await shown(page)).find((s) => s.starts)!.text;
    await go(page, { kind: "start" });
    await go(page, { kind: "place", file: PLAIN, span: "", share: (at.page - 1) / at.pages, from: "web" });
    expect(await info(page)).toEqual({ ...at, cause: "jump" });
    await page.evaluate((l) => window.E.setLook(l), { ...LOOK, columns: 1 as const, size: 25 });
    expect((await shown(page)).map((s) => s.text)).toContain(top);
  });

  test("an id that is there twice means its first place, and a page never reports the wrong one", async ({ page }) => {
    await open(page, { columns: 1 });
    await go(page, { kind: "place", file: THREE, span: "kobo.3.1", from: "web" });
    expect((await shown(page)).map((s) => s.text)).toContain(sentence("Three", 3, 1).trim());
    // Sentences that are not shown count as the next one that is.
    await go(page, { kind: "place", file: THREE, span: "kobo.110.1", from: "web" });
    expect((await shown(page)).filter((s) => s.starts).map((s) => s.text)).toContain(sentence("Three", 15, 1).trim());
    // From there on every id is a second one: only an earlier place can be named.
    for (let i = await info(page); i.page < i.pages; i = await turn(page));
    expect((await info(page)).firstSpan).toBe("kobo.14.3");
  });

  test("a chapter that is not well-formed is still read", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: BROKEN });
    expect((await shown(page)).map((s) => s.text)).toEqual(["Salt & pepper", "still here"]);
    expect(await info(page)).toMatchObject({ firstSpan: "kobo.1.1", pages: 1, atEnd: true });
    expect(await page.evaluate(() => window.BAD)).toBeUndefined();
  });

  test("the ends of the book hold, and a place that is not in it says so", async ({ page }) => {
    await open(page);
    await go(page, { kind: "start" });
    await page.evaluate(() => window.E.prev());
    await go(page, { kind: "href", file: BROKEN });
    await page.evaluate(() => window.E.next());
    await page.waitForTimeout(300);
    expect(await page.evaluate(() => window.log.page.map((p) => p.file))).toEqual([CHAPTERS[0].file, BROKEN]);
    await go(page, { kind: "href", file: "OEBPS/Text/none.xhtml" });
    expect(await page.evaluate(() => window.log.error)).toEqual([{ message: "This place is not in the book." }]);
    expect((await info(page)).file).toBe(BROKEN);
  });

  test("the filler page of kepubify is never shown", async ({ page }) => {
    const filler = { file: "OEBPS/kepubify-titlepage-dummy.xhtml", mediaType: "application/xhtml+xml", size: 245 };
    await open(page, {}, [filler, ...CHAPTERS.slice(1)]);
    await go(page, { kind: "start" });
    expect((await shown(page))[0].text).toBe("Chapter One");
    await page.evaluate(() => window.E.prev());
    await page.waitForTimeout(300);
    // A book just begun on the Kobo.
    await go(page, { kind: "place", file: filler.file, span: "", from: "kobo" });
    expect(await page.evaluate(() => window.log.page.map((p) => [p.file, p.page]))).toEqual([[ONE, 1], [ONE, 1]]);
    expect(await page.evaluate(() => window.log.error)).toEqual([]);
    expect(server.asked).not.toContain(filler.file);
  });

  test("a stretched cover drawing keeps its shape", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: `${T}drawn.xhtml` });
    const shape = await page.evaluate(() => {
      const svg = window.leaf().contentDocument!.querySelector("svg")!;
      const b = svg.querySelector("image")!.getBoundingClientRect();
      return Math.round((b.width / b.height) * 100);
    });
    expect(shape).toBe(67); // 400 to 600
  });

  test("the last of several jumps wins", async ({ page }) => {
    server.delay.set(TWO, 400);
    await open(page);
    await page.evaluate(([a, b]) => Promise.all([
      window.E.goTo({ kind: "href", file: a }), window.E.goTo({ kind: "place", file: b, span: "kobo.5.1", from: "web" }),
    ]), [TWO, ONE]);
    await page.waitForTimeout(300);
    expect(await page.evaluate(() => window.log.page.map((p) => p.file))).toEqual([ONE]);
    expect(await page.evaluate(() => [...document.querySelectorAll("iframe")].filter((f) => f.style.visibility === "visible").length)).toBe(1);
  });

  test("a chapter made ready ahead comes at once, and only three are kept", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: TWO });
    await settled(page);
    // The page event comes before next() returns: nothing was waited for.
    const at = await page.evaluate(() => {
      window.E.prev();
      return window.log.page.at(-1)!;
    });
    expect(at).toMatchObject({ file: ONE, cause: "turn" });
    expect(at.page).toBe(at.pages);
    for (const file of [THREE, PLAIN, PICTURES]) await go(page, { kind: "href", file });
    await page.waitForTimeout(700);
    expect(await page.evaluate(() => document.querySelectorAll("iframe").length)).toBe(3);
    await page.evaluate(() => window.E.destroy());
    expect(await page.evaluate(() => document.getElementById("box")!.childElementCount)).toBe(0);
  });

  test("a neighbour built before a size change is laid out anew when it is reached", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: TWO });
    await settled(page);
    const at = await page.evaluate((l) => {
      window.E.setLook(l);
      window.E.prev();
      return window.log.page.at(-1)!;
    }, { ...LOOK, size: 28 });
    expect(at.page).toBe(at.pages);
    await still(page);
    expect((await shown(page)).at(-1)!.text).toBe(sentence("One", 80, 3).trim());
    expect(await page.evaluate(() => getComputedStyle(window.leaf().contentDocument!.getElementById("kobo.80.3")!).fontSize)).toBe("28px");
  });
});

test.describe("text marks and input", () => {
  test.use({ viewport: { width: 1372, height: 800 } });

  /** The middle of some words on the page. */
  const middle = (page: Page, id: string, from: number, to: number) =>
    page.evaluate(([id, from, to]) => {
      const t = window.leaf().contentDocument!.getElementById(id)!.firstChild!;
      const r = t.ownerDocument!.createRange();
      r.setStart(t, from);
      r.setEnd(t, to);
      const b = r.getClientRects()[0];
      return { x: b.left + b.width / 2, y: b.top + b.height / 2, left: b.left, right: b.right, top: b.top, bottom: b.bottom };
    }, [id, from, to] as const);

  /** The colour of one point of the screen. */
  async function color(page: Page, x: number, y: number): Promise<number[]> {
    const png = (await page.screenshot({ clip: { x: Math.round(x), y: Math.round(y), width: 1, height: 1 } })).toString("base64");
    return page.evaluate(async (png) => {
      const img = new Image();
      img.src = `data:image/png;base64,${png}`;
      await img.decode();
      const c = document.createElement("canvas").getContext("2d")!;
      c.drawImage(img, 0, 0);
      return [...c.getImageData(0, 0, 1, 1).data.slice(0, 3)];
    }, png);
  }
  const near = (a: number[], b: number[]) => a.every((v, i) => Math.abs(v - b[i]) <= 6);

  test("selecting with the mouse gives sentences and exact letters", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: ONE });
    const at = BIG_WORDS.indexOf("äöü") + 2;
    const from = await middle(page, "kobo.2.7", at, at + 1);
    const to = await middle(page, "kobo.3.1", 4, 7); // "One 3.1 the lamp"
    await page.mouse.move(from.left + 1, from.y);
    await page.mouse.down();
    await page.mouse.move(to.right, to.y, { steps: 5 });
    await page.mouse.up();
    await expect.poll(() => page.evaluate(() => window.log.select.length)).toBe(1);
    const s = (await page.evaluate(() => window.E.selection()))!;
    expect(s).toMatchObject({ file: ONE, start: { span: "kobo.2.7", char: at }, end: { span: "kobo.3.1", char: 7 } });
    // The rocket counts as two, as on the Kobo.
    expect(s.text.replace(/\s+/g, " ")).toBe("äöü and \u{1F680} rockets fly. One 3.1");
    // The click at the end of the selection, and the one that clears it, turn nothing.
    await page.mouse.click(700, 790);
    await page.waitForTimeout(250);
    expect(await page.evaluate(() => [window.log.tap.length, window.log.select.length, window.E.selection()])).toEqual([0, 2, null]);
  });

  test("marks colour exactly their letters, and a click on one names it", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: ONE });
    const range = (span: string, a: number, b: number) => ({ file: ONE, start: { span, char: a }, end: { span, char: b } });
    const marks: Mark[] = [
      { id: "wide", style: "highlight", range: { file: ONE, start: { span: "kobo.3.1", char: 8 }, end: { span: "kobo.3.3", char: 7 } } },
      { id: "note", style: "note", range: range("kobo.3.2", 8, 16) },
      { id: "hit", style: "hit", range: range("kobo.4.1", 8, 16) },
      { id: "lost", style: "highlight", range: range("kobo.777.1", 0, 5) },
      { id: "elsewhere", style: "highlight", range: { ...range("kobo.2.1", 0, 3), file: TWO } },
    ];
    await page.evaluate((m) => window.E.setMarks(m), marks);
    const [paper, yellow, green] = [[255, 253, 249], [255, 226, 138], [191, 224, 201]];
    const corner = async (id: string, a: number, b: number) => {
      const m = await middle(page, id, a, b);
      return color(page, m.x, m.top + 2);
    };
    expect(near(await corner("kobo.3.1", 0, 3), paper)).toBe(true);
    expect(near(await corner("kobo.3.1", 9, 10), yellow)).toBe(true);
    expect(near(await corner("kobo.3.3", 5, 6), yellow)).toBe(true);
    expect(near(await corner("kobo.3.3", 9, 10), paper)).toBe(true);
    expect(near(await corner("kobo.4.1", 9, 10), green)).toBe(true);

    for (const [id, a, b] of [["kobo.3.1", 8, 11], ["kobo.3.2", 8, 11], ["kobo.4.1", 8, 11], ["kobo.4.2", 8, 11]] as const) {
      const m = await middle(page, id, a, b);
      await page.mouse.click(m.x, m.y);
      await page.waitForTimeout(600); // two single clicks, not a double one
    }
    // The shortest of two; a search hit is no mark to open.
    expect(await page.evaluate(() => window.log.mark)).toEqual([{ id: "wide" }, { id: "note" }]);
    expect(await page.evaluate(() => window.log.tap.length)).toBe(2);
    // In the margin beside a marked line nothing is meant.
    const line = await middle(page, "kobo.3.1", 9, 10);
    await page.mouse.click(20, line.y);
    expect(await page.evaluate(() => [window.log.mark.length, window.log.tap.at(-1)])).toEqual([2, { x: 20, y: Math.round(line.y) }].map((v) => (typeof v === "number" ? v : { x: 20, y: expect.any(Number) })));

    await page.evaluate(() => window.E.setMarks([]));
    expect(near(await corner("kobo.3.1", 9, 10), paper)).toBe(true);
  });

  test("a range opens the page with its first letter", async ({ page }) => {
    await open(page, { columns: 1 });
    // Deep in the sentence that covers several screens.
    const char = LONG.length - 60;
    await go(page, { kind: "range", range: { file: ONE, start: { span: "kobo.42.1", char }, end: { span: "kobo.42.1", char: char + 5 } } });
    const m = await middle(page, "kobo.42.1", char, char + 5);
    expect(m.left).toBeGreaterThan(0);
    expect(m.right).toBeLessThan(1372);
    expect((await info(page)).page).toBeGreaterThan(1);
  });

  test("links inside the book are followed, others only reported", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: ONE });
    const click = async (id: string) => {
      const m = await middle(page, id, 0, 3);
      await page.mouse.click(m.x, m.y);
    };
    await click("kobo.2.4");
    expect(await page.evaluate(() => window.log.link)).toEqual([{ url: "https://example.com/a?b=1" }]);
    expect((await info(page)).cause).toBe("jump");
    // An empty anchor means what follows it.
    await click("kobo.2.6");
    await expect.poll(async () => (await info(page)).cause).toBe("link");
    expect((await shown(page)).filter((s) => s.starts).map((s) => s.id)).toContain("kobo.61.1");
    await go(page, { kind: "href", file: ONE });
    await click("kobo.2.2");
    await expect.poll(async () => (await info(page)).file).toBe(TWO);
    expect((await shown(page)).filter((s) => s.starts).map((s) => s.text)).toContain(sentence("Two", 31, 1).trim());
    expect(await page.evaluate(() => window.log.tap.length)).toBe(0);
  });

  test("keys pressed on the page are handed on", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: ONE });
    await page.mouse.click(700, 790);
    await page.keyboard.press("ArrowRight");
    expect(await page.evaluate(() => window.log.key.map((k) => k.key))).toEqual(["ArrowRight"]);
    // Also after the chapter has changed below the keyboard.
    await settled(page);
    await go(page, { kind: "href", file: TWO });
    expect(await page.evaluate(() => document.activeElement === window.leaf())).toBe(true);
    await page.keyboard.press("PageDown");
    expect(await page.evaluate(() => window.log.key.map((k) => k.key))).toEqual(["ArrowRight", "PageDown"]);
  });

  test("a focused link on another page does not scroll the text", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: ONE });
    const before = await shown(page);
    await page.evaluate(() => {
      const doc = window.leaf().contentDocument!;
      doc.querySelector<HTMLElement>('a[href="cover.xhtml"]')!.focus();
      doc.getElementById("kobo.70.1")!.scrollIntoView();
    });
    await page.waitForTimeout(100);
    expect(await shown(page)).toEqual(before);
  });

  test("a book runs no scripts and asks no other server", async ({ page }) => {
    const others: string[] = [];
    page.on("request", (r) => {
      if (/^https?:/.test(r.url()) && !r.url().startsWith(server.origin)) others.push(r.url());
    });
    await open(page);
    await go(page, { kind: "href", file: ONE });
    await settled(page);
    expect(await page.evaluate(() => window.BAD)).toBeUndefined();
    expect(server.asked).not.toContain(`${T}evil.js`);
    expect(others).toEqual([]);
  });
});

test.describe("on a phone", () => {
  test.use(phone("iPhone 15"));

  test("a tap, a swipe and a long press are told apart", async ({ page }) => {
    await open(page, { columns: 1 });
    await go(page, { kind: "href", file: TWO });
    await page.touchscreen.tap(30, 300);
    await expect.poll(() => page.evaluate(() => window.log.tap)).toEqual([{ x: 30, y: 300 }]);
    const finger = (steps: [string, number, number, boolean?][], pause = 0) =>
      page.evaluate(async ({ steps, pause }) => {
        const doc = window.leaf().contentDocument!;
        for (const [type, x, y, second] of steps) {
          doc.body.dispatchEvent(new PointerEvent(type, {
            bubbles: true, pointerType: "touch", isPrimary: !second, pointerId: second ? 8 : 7, clientX: x, clientY: y,
          }));
          if (pause) await new Promise((r) => setTimeout(r, pause));
        }
      }, { steps, pause });
    await finger([["pointerdown", 300, 400], ["pointermove", 200, 410], ["pointerup", 120, 410]]);
    await finger([["pointerdown", 100, 400], ["pointerup", 260, 420]]);
    // Down the page, too short, slow (a long press), taken away by the system, with two fingers.
    await finger([["pointerdown", 200, 200], ["pointerup", 250, 400]]);
    await finger([["pointerdown", 200, 200], ["pointerup", 225, 200]]);
    await finger([["pointerdown", 200, 200], ["pointerup", 201, 200]], 600);
    await finger([["pointerdown", 300, 400], ["pointercancel", 200, 400], ["pointerup", 100, 400]]);
    await finger([["pointerdown", 300, 400], ["pointerdown", 100, 400, true], ["pointerup", 100, 400], ["pointerup", 300, 400, true]]);
    expect(await page.evaluate(() => [window.log.swipe, window.log.tap.length])).toEqual([[{ by: 1 }, { by: -1 }], 1]);
  });
});

test.describe("when the connection is gone", () => {
  test.use({ viewport: { width: 1372, height: 800 } });

  test("the rest of the book can be read, with its styles", async ({ page }) => {
    await open(page);
    await go(page, { kind: "href", file: ONE });
    await settled(page);
    await server.stop();
    await go(page, { kind: "place", file: PLAIN, span: "", share: 0, from: "web" });
    expect((await shown(page))[0].text).toBe(sentence("Plain", 1, 1).trim());
    expect(await page.evaluate(() => getComputedStyle(window.leaf().contentDocument!.querySelector("p")!).textIndent)).toBe("17px");
    await go(page, { kind: "place", file: THREE, span: "kobo.4.1", from: "web" });
    expect((await shown(page)).map((s) => s.text)).toContain(sentence("Three", 4, 1).trim());
    expect(await page.evaluate(() => getComputedStyle(window.leaf().contentDocument!.querySelector("p")!).textIndent)).toBe("23px");
    expect(await page.evaluate(() => window.log.error)).toEqual([]);
  });

  test("a chapter that is not there yet says so, the page stays, and later it comes", async ({ page }) => {
    await open(page);
    server.failing.add(TWO);
    await go(page, { kind: "href", file: ONE });
    const at = await info(page);
    await server.stop();
    await go(page, { kind: "href", file: TWO });
    expect(await page.evaluate(() => window.log.error)).toEqual([{ message: "No connection to the server. This chapter is not loaded yet." }]);
    expect(await info(page)).toEqual(at);
    expect((await shown(page))[0].text).toBe("Chapter One");
    server.failing.clear();
    await server.start();
    await go(page, { kind: "href", file: TWO });
    expect((await shown(page))[0].text).toBe(sentence("Two", 1, 1).trim());
  });

  test("a picture that could not be loaded comes later, and the place stays", async ({ page }) => {
    server.failing.add("OEBPS/Images/late.svg");
    await open(page, { columns: 1 });
    await go(page, { kind: "place", file: PICTURES, span: "kobo.20.1", from: "web" });
    const before = await info(page);
    const width = () => page.evaluate(() => window.leaf().contentDocument!.querySelector("img")!.naturalWidth);
    expect(await width()).toBe(0);
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await page.waitForTimeout(100);
    server.failing.clear();
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await expect.poll(width, { timeout: 2000 }).toBe(600); // not only at the next try by the clock
    await page.waitForTimeout(150);
    expect((await shown(page)).filter((s) => s.starts).map((s) => s.id)).toContain(before.firstSpan);
  });

  test("a slow picture does not hold up the page", async ({ page }) => {
    server.delay.set("OEBPS/Images/late.svg", 2500);
    await open(page, { columns: 1 });
    const ms = await page.evaluate(async (file) => {
      const t = performance.now();
      await window.E.goTo({ kind: "place", file, span: "kobo.20.1", from: "web" });
      return performance.now() - t;
    }, PICTURES);
    expect(ms).toBeLessThan(2000);
    const { firstSpan } = await info(page);
    await page.waitForTimeout(2600);
    expect(await page.evaluate(() => window.leaf().contentDocument!.querySelector("img")!.naturalWidth)).toBe(600);
    expect((await shown(page)).filter((s) => s.starts).map((s) => s.id)).toContain(firstSpan);
  });
});

test("a jump into the next chapter right after a new text size finds the sentence", async ({ page }) => {
  await open(page, { columns: 2 });
  await go(page, { kind: "place", file: TWO, span: "", share: 0.7, from: "web" });
  const span = (await info(page)).firstSpan!;
  await go(page, { kind: "href", file: ONE });
  await settled(page);
  const there = await page.evaluate(async ({ look, file, span }) => {
    window.E.setLook(look);
    return window.E.goTo({ kind: "place", file, span, from: "web" });
  }, { look: { ...LOOK, size: 30 }, file: TWO, span });
  expect(there).toBe(true);
  expect((await shown(page)).map((s) => s.id)).toContain(span);
});
