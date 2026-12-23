// The web reader as a whole, in WebKit against the real server with nothing
// answered by the test: reading through a gap in the signal, and one book read
// in turn on the web and on a Kobo. The Kobo is played by its own two calls
// (the state of a book, asked on opening and sent on closing); the pretend
// Kobo plays the same trip in internal/api/reader_kobo_test.go.
import { expect, type APIRequestContext, type Page } from "@playwright/test";
import type { components } from "../src/api/schema";
import { addBooks, asOnHomeNetwork, expectKepubs, getBook, test, watchErrors } from "./helpers";

type Places = components["schemas"]["ReaderPlaces"];
type ReaderBook = components["schemas"]["ReaderBook"];
type Highlight = components["schemas"]["ReaderHighlight"];

async function voyage(request: APIRequestContext) {
  const [id] = await addBooks(request, "voyage.epub");
  await expectKepubs(request, [id]);
  const book = (await (await request.get(`/api/reader/${id}`)).json()) as ReaderBook;
  // Without the blank page kepubify puts in front: chapter 1 is chapters[0].
  return { id, book, chapters: book.chapters.filter((c) => !c.file.includes("titlepage-dummy")) };
}

const places = async (request: APIRequestContext, id: number) =>
  (await (await request.get(`/api/reader/${id}/place`)).json()) as Places;

/** The sentences at least partly on the page, as "chapter:sentence", and whether each starts there. */
const shown = (page: Page) =>
  page.evaluate(() => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const [w, h] = [frame.clientWidth, frame.clientHeight];
    return [...frame.contentDocument!.querySelectorAll(".koboSpan")].flatMap((e) => {
      const boxes = [...e.getClientRects()].filter((r) => r.width > 0 && r.height > 0);
      const inside = (r: DOMRect) => r.right > 1 && r.left < w - 1 && r.bottom > 1 && r.top < h - 1;
      const m = /Chapter (\d+), sentence (\d+)/.exec(e.textContent!);
      return m && boxes.some(inside)
        ? [{ name: `${m[1]}:${m[2]}`, chapter: Number(m[1]), sentence: Number(m[2]), id: e.id, starts: inside(boxes[0]) }]
        : [];
    });
  });

const names = async (page: Page) => (await shown(page)).map((s) => s.name);

/** The span a report of this page names: the first that starts on it, a chapter's heading too. */
const reported = (page: Page) =>
  page.evaluate(() => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const [w, h] = [frame.clientWidth, frame.clientHeight];
    return [...frame.contentDocument!.querySelectorAll(".koboSpan")].find((e) => {
      const r = e.getClientRects()[0];
      return r && r.right > 1 && r.left < w - 1 && r.bottom > 1 && r.top < h - 1;
    })!.id;
  });

const still = (page: Page) => page.waitForTimeout(250); // a page turn slides for 180 ms

async function open(page: Page, id: number) {
  await asOnHomeNetwork(page);
  await page.goto(`/read/${id}`);
  await expect(page.locator(".reader-box iframe").first()).toBeVisible();
  await expect.poll(async () => (await shown(page)).length).toBeGreaterThan(0);
}

async function turn(page: Page, key = "ArrowRight") {
  const before = JSON.stringify(await shown(page));
  await page.keyboard.press(key);
  await expect.poll(async () => JSON.stringify(await shown(page))).not.toBe(before);
  await still(page);
}

/** Collects the chapters the window has fetched; resolves once it has them all. */
function wholeBook(page: Page, files: string[]) {
  const got = new Set<string>();
  page.on("requestfinished", (r) => {
    const path = decodeURIComponent(new URL(r.url()).pathname);
    const file = files.find((f) => path.endsWith(`/${f}`));
    if (file) got.add(file);
  });
  return () => expect.poll(() => files.filter((f) => !got.has(f)), { message: "chapters not fetched yet" }).toEqual([]);
}

/** The sentence id of a sentence of the test book, as the kepub numbers them. */
async function spanOf(request: APIRequestContext, id: number, book: ReaderBook, file: string, sentence: number) {
  const res = await request.get(`/api/reader/${id}/files/${book.sha}/${file}`);
  const html = await res.text();
  const m = [...html.matchAll(/<span class="koboSpan" id="(kobo\.\d+\.\d+)">([^<]*)/g)].find((m) => m[2].includes(`sentence ${sentence},`));
  expect(m, `sentence ${sentence} in ${file}`).toBeTruthy();
  return m![1];
}

// ---- the signal ----

test("reading goes on without a connection, a chapter further, and everything arrives", async ({ page, context, request }) => {
  const { id, chapters } = await voyage(request);
  const all = wholeBook(page, chapters.map((c) => c.file));
  await open(page, id);
  await turn(page);
  const before = await reported(page);
  await expect.poll(async () => (await places(request, id)).place?.span).toBe(before);
  await all();

  await context.setOffline(true);
  // Page by page over two chapter ends, with no server.
  for (let n = 0; n < 8 && !(await names(page)).some((s) => s.startsWith("3:")); n++) await turn(page);
  expect((await shown(page))[0]).toMatchObject({ chapter: 3, sentence: 1 });
  await turn(page);
  const last = await reported(page);
  const [words] = (await shown(page)).filter((s) => s.starts);
  expect(words.chapter).toBe(3);
  await expect(page.getByText("Your place is kept here")).toBeVisible();

  // A highlight made now waits too.
  await page.evaluate((n) => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const doc = frame.contentDocument!;
    const span = [...doc.querySelectorAll(".koboSpan")].find((e) => e.textContent!.includes(`sentence ${n},`))!;
    const range = doc.createRange();
    range.selectNodeContents(span);
    doc.getSelection()!.removeAllRanges();
    doc.getSelection()!.addRange(range);
  }, words.sentence);
  await page.getByRole("toolbar", { name: "Selected text" }).getByRole("button", { name: "Highlight" }).click();
  const saved = async () => ((await (await request.get(`/api/reader/${id}/highlights`)).json()) as { items: Highlight[] }).items;
  expect((await places(request, id)).place?.span, "the server has not heard of it").toBe(before);
  expect(await saved()).toEqual([]);

  await context.setOffline(false);
  await expect.poll(async () => (await places(request, id)).place, { timeout: 25_000 }).toMatchObject({ file: chapters[2].file, span: last, from: "web" });
  await expect.poll(async () => (await saved()).map((h) => h.text.trim()), { timeout: 25_000 }).toEqual([
    `Chapter 3, sentence ${words.sentence}, where the sail stands full and the water goes by.`,
  ]);
  await expect(page.getByText("Your place is kept here")).toBeHidden();
  // The page stays as it was: nothing jumped, nothing is offered.
  expect(await reported(page)).toBe(last);
  await expect(page.getByRole("button", { name: "Go there" })).toBeHidden();
});

test("a window closed without a connection hands its place over when the next one opens", async ({ page, context, request }) => {
  const { id, chapters } = await voyage(request);
  const all = wholeBook(page, chapters.map((c) => c.file));
  await open(page, id);
  await all();
  await context.setOffline(true);
  for (let n = 0; n < 4 && !(await names(page)).some((s) => s.startsWith("2:")); n++) await turn(page);
  const last = await reported(page);
  const words = (await shown(page)).find((s) => s.starts)!;
  expect(words.chapter).toBe(2);
  // The window goes, with the events a browser sends then. (WebKit under test
  // does not finish page.close() with them, so it is left for a blank page.)
  await page.goto("about:blank");
  await page.close();
  await context.setOffline(false);
  expect((await places(request, id)).place, "not sent yet").toBeNull();

  const again = await context.newPage();
  await open(again, id);
  expect((await places(request, id)).place).toMatchObject({ file: chapters[1].file, span: last });
  await expect.poll(() => names(again)).toContain(words.name);
});

// ---- web and Kobo ----

/** A new Kobo: what it asks on opening a book and tells on closing it. */
async function kobo(request: APIRequestContext, bookId: number) {
  const res = await request.post("/api/kobo/devices", { data: { name: "Test Kobo" } });
  expect(res.status()).toBe(201);
  const address = new URL(((await res.json()) as components["schemas"]["KoboDevice"]).apiEndpoints[0]).pathname;
  const uuid = (await getBook(request, bookId)).uuid;
  const url = `${address}/v1/library/${uuid}/state`;
  return {
    async open() {
      const res = await request.get(url);
      expect(res.ok()).toBeTruthy();
      const [state] = (await res.json()) as { CurrentBookmark: { ProgressPercent?: number; Location?: { Source: string; Value: string } } }[];
      return state.CurrentBookmark;
    },
    async close(file: string, span: string, percent: number) {
      // A Kobo's clock tells whole seconds: this report must be from a later one than the last.
      const next = Math.floor(Date.now() / 1000) * 1000 + 1000;
      await expect.poll(() => Date.now() >= next).toBe(true);
      const now = new Date().toISOString().replace(/\.\d+Z$/, "Z");
      const res = await request.put(url, {
        data: {
          ReadingStates: [{
            EntitlementId: uuid, LastModified: now,
            StatusInfo: { Status: "Reading", LastModified: now, TimesStartedReading: 1 },
            CurrentBookmark: {
              LastModified: now, ProgressPercent: percent, ContentSourceProgressPercent: 50,
              Location: { Source: file, Type: "KoboSpan", Value: span },
            },
          }],
        },
      });
      expect(res.ok()).toBeTruthy();
    },
  };
}

test("read on the web, open on the Kobo, read on there, open on the web", async ({ page, request }) => {
  const { id, book, chapters } = await voyage(request);
  expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "reading" } })).ok()).toBeTruthy();
  const device = await kobo(request, id);
  const errors = watchErrors(page);

  await open(page, id);
  await turn(page, "End");
  await turn(page);
  await turn(page);
  const web = await reported(page);
  expect((await shown(page))[0].chapter).toBe(2);
  await expect.poll(async () => (await places(request, id)).place?.span, { timeout: 15_000 }).toBe(web);

  // The Kobo is told the very sentence.
  const told = await device.open();
  expect(told.Location).toMatchObject({ Source: chapters[1].file, Value: web });

  // Reading on there while the window stays open: it is offered, not jumped to.
  const there = await spanOf(request, id, book, chapters[2].file, 31);
  await device.close(chapters[2].file, there, 63);
  await expect(page.getByText("Your Kobo moved to 63 %")).toBeVisible();
  expect(await reported(page)).toBe(web);
  await page.getByRole("button", { name: "Go there" }).click();
  // A Kobo stores the sentence after the top one: the page holds the end of the one before.
  await expect.poll(() => names(page)).toContain("3:30");

  // A new window opens there by itself.
  await page.reload();
  await expect.poll(async () => names(page).catch(() => [])).toContain("3:30");
  expect((await places(request, id)).place).toMatchObject({ file: chapters[2].file, span: there, percent: 63, from: "kobo" });

  // And back: a page further on the web goes to the Kobo again.
  await turn(page);
  const further = await reported(page);
  await expect.poll(async () => (await places(request, id)).place?.span, { timeout: 15_000 }).toBe(further);
  expect((await device.open()).Location).toMatchObject({ Source: chapters[2].file, Value: further });
  errors.expectNone();
});

test("reading on loads neither the book's details nor its highlights again", async ({ page, request }) => {
  const { id } = await voyage(request);
  await request.patch(`/api/books/${id}/reading`, { data: { status: "reading" } });
  await open(page, id);
  await page.waitForTimeout(1000); // the event of the change above, if it is late
  const asked: string[] = [];
  page.on("request", (r) => asked.push(`${r.method()} ${new URL(r.url()).pathname}`));
  await turn(page);
  // The report's own event has reached the window: it asks for the place again.
  await expect.poll(() => asked).toContain(`GET /api/reader/${id}/place`);
  await page.waitForTimeout(700);
  expect(asked).toContain(`PUT /api/reader/${id}/place`);
  expect(asked).not.toContain(`GET /api/reader/${id}`);
  expect(asked).not.toContain(`GET /api/reader/${id}/highlights`);
});
