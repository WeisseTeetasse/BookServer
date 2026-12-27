// The reader window (/read/:bookId) in WebKit, with a real book from the
// server. The place calls are answered by the test, so that it can see each
// report and set up places. What is on a page is read from the page itself.
import { expect, type APIRequestContext, type Page } from "@playwright/test";
import type { components } from "../src/api/schema";
import { addBooks, asOnHomeNetwork, expectKepubs, test, watchErrors } from "./helpers";

type Places = components["schemas"]["ReaderPlaces"];
type Place = NonNullable<Places["place"]>;
type Report = components["schemas"]["ReaderReport"];

const NOWHERE: Places = { place: null, otherPlace: null, lookupMinutes: 5 };

async function voyage(request: APIRequestContext) {
  const [id] = await addBooks(request, "voyage.epub");
  await expectKepubs(request, [id]);
  const res = await request.get(`/api/reader/${id}`);
  const book = (await res.json()) as components["schemas"]["ReaderBook"];
  // Without the blank page kepubify puts in front: chapter 1 is chapters[0].
  return { id, book, chapters: book.chapters.filter((c) => !c.file.includes("titlepage-dummy")) };
}

/** Answers the place calls of one book and records what the reader sends. */
async function places(page: Page, id: number, first: Places = NOWHERE) {
  const state = { places: first, reports: [] as Report[], chosen: [] as unknown[], offline: false };
  await page.route(`**/api/reader/${id}/place`, async (r) => {
    if (state.offline) return r.abort("internetdisconnected");
    if (r.request().method() === "PUT") state.reports.push(r.request().postDataJSON() as Report);
    await r.fulfill({ json: state.places });
  });
  await page.route(`**/api/reader/${id}/place/choose`, async (r) => {
    state.chosen.push(r.request().postDataJSON());
    state.places = { ...state.places, otherPlace: null };
    await r.fulfill({ json: state.places });
  });
  return state;
}

/** The sentences at least partly inside the page on screen, as [chapter, number]. */
const shown = (page: Page) =>
  page.evaluate(() => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const [w, h] = [frame.clientWidth, frame.clientHeight];
    return [...frame.contentDocument!.querySelectorAll(".koboSpan")].flatMap((e) => {
      const boxes = [...e.getClientRects()].filter((r) => r.width > 0 && r.height > 0);
      const inside = (r: DOMRect) => r.right > 1 && r.left < w - 1 && r.bottom > 1 && r.top < h - 1;
      const m = /Chapter (\d+), sentence (\d+)/.exec(e.textContent!);
      return m && boxes.some(inside)
        ? [{ chapter: Number(m[1]), sentence: Number(m[2]), id: e.id, starts: inside(boxes[0]) }]
        : [];
    });
  });

/** A colour or size of the book's page as the frame computes it. */
const inPage = (page: Page, property: string) =>
  page.evaluate((property) => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    return frame.contentWindow!.getComputedStyle(frame.contentDocument!.documentElement).getPropertyValue(property);
  }, property);

const folios = (page: Page) => page.locator(".reader-folios span").allTextContents();
const still = (page: Page) => page.waitForTimeout(250); // a page turn slides for 180 ms

async function open(page: Page, id: number, query = "") {
  await asOnHomeNetwork(page);
  await page.goto(`/read/${id}${query}`);
  await expect(page.locator(".reader-box iframe").first()).toBeVisible();
  await expect.poll(async () => (await shown(page)).length).toBeGreaterThan(0);
}

async function turn(page: Page, key = "ArrowRight") {
  const before = JSON.stringify(await shown(page));
  await page.keyboard.press(key);
  await expect.poll(async () => JSON.stringify(await shown(page))).not.toBe(before);
  await still(page);
}

test("opens a book as two pages and reports only after a page was turned", async ({ page, request }) => {
  const { id, book, chapters } = await voyage(request);
  const server = await places(page, id);
  const errors = watchErrors(page);
  await open(page, id);

  await expect(page).toHaveTitle("The Long Voyage");
  await expect(page.locator(".reader")).toHaveAttribute("data-window", "book");
  await expect(page.locator(".reader-heads span")).toHaveText(["The Long Voyage", "Setting out"]);
  expect(await folios(page)).toEqual(["1", "2"]);
  const first = await shown(page);
  expect(first[0]).toMatchObject({ chapter: 1, sentence: 1 });
  await expect(page.getByRole("button", { name: "Close the reader" })).toBeVisible();
  await still(page);
  expect(server.reports, "nothing is reported before a page is turned").toEqual([]);

  await turn(page);
  expect(await folios(page)).toEqual(["3", "4"]);
  const second = await shown(page);
  await expect.poll(() => server.reports.length).toBe(1);
  const starts = second.filter((s) => s.starts)[0];
  expect(server.reports[0]).toMatchObject({
    file: chapters[0].file,
    span: starts.id,
    page: 2,
    lookup: false,
    lookupSeconds: 0,
    finished: false,
  });
  expect(server.reports[0].session.length).toBeGreaterThanOrEqual(8);
  // Turning hides the bars; a click in the middle brings them back.
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "off");
  await page.mouse.click(720, 450);
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "on");
  errors.expectNone();
});

test("turns with space, page keys and clicks at the sides, and goes to the chapter's ends", async ({ page, request }) => {
  const { id } = await voyage(request);
  await places(page, id);
  await open(page, id);
  await turn(page, " ");
  expect(await folios(page)).toEqual(["3", "4"]);
  await turn(page, "PageUp");
  expect(await folios(page)).toEqual(["1", "2"]);
  await turn(page, "PageDown");
  await turn(page, "Shift+ ");
  expect(await folios(page)).toEqual(["1", "2"]);

  const box = (await page.locator(".reader-box").boundingBox())!;
  const at = async (share: number) => {
    const before = JSON.stringify(await shown(page));
    await page.mouse.click(box.x + box.width * share, box.y + box.height / 2);
    await expect.poll(async () => JSON.stringify(await shown(page))).not.toBe(before);
    await still(page);
  };
  await at(0.9);
  expect(await folios(page)).toEqual(["3", "4"]);
  await at(0.1);
  expect(await folios(page)).toEqual(["1", "2"]);

  await turn(page, "End");
  expect((await shown(page)).at(-1)).toMatchObject({ chapter: 1, sentence: 60 });
  await turn(page);
  expect((await shown(page))[0]).toMatchObject({ chapter: 2, sentence: 1 });
  await turn(page);
  await turn(page, "Home");
  expect((await shown(page))[0]).toMatchObject({ chapter: 2, sentence: 1 });
});

test("a jump from the contents is a lookup: back, or read on from there", async ({ page, request }) => {
  const { id, book, chapters } = await voyage(request);
  const server = await places(page, id);
  const errors = watchErrors(page);
  await open(page, id);
  await turn(page);
  const mine = await shown(page);
  await expect.poll(() => server.reports.length).toBe(1);

  await page.mouse.click(720, 450);
  await page.getByRole("button", { name: "Contents" }).click();
  const list = page.getByRole("complementary", { name: "Contents" });
  await expect(list.locator(".reader-row")).toHaveText([/Setting out.*page 3 of/, /Open water.*%/, /The calm.*%/, /Landfall.*%/]);
  await list.getByRole("button", { name: /The calm/ }).click();
  await expect(page.getByText("Looking something up")).toBeVisible();
  await expect.poll(async () => (await shown(page))[0]).toMatchObject({ chapter: 3, sentence: 1 });
  await expect(list.locator(".reader-now")).toContainText("The calm");
  await expect(list.locator(".reader-row").first()).toContainText("read");
  await still(page);
  expect(server.reports.length, "a jump alone reports nothing").toBe(1);

  await turn(page);
  await expect.poll(() => server.reports.length, { timeout: 15_000 }).toBe(2);
  expect(server.reports[1]).toMatchObject({ file: chapters[2].file, page: 2, lookup: true });

  await page.getByRole("button", { name: "Back to your place" }).click();
  await expect.poll(async () => JSON.stringify(await shown(page))).toBe(JSON.stringify(mine));
  await expect(page.getByText("Looking something up")).toBeHidden();

  await list.getByRole("button", { name: /Landfall/ }).click();
  await expect.poll(async () => (await shown(page))[0]).toMatchObject({ chapter: 4, sentence: 1 });
  await page.getByRole("button", { name: "Read on from here" }).click();
  await expect(page.getByText("Looking something up")).toBeHidden();
  await expect.poll(() => server.reports.at(-1)).toMatchObject({ file: chapters[3].file, page: 1, lookup: false, lookupSeconds: 0 });
  await page.keyboard.press("Escape");
  await expect(list).toBeHidden();
  errors.expectNone();
});

test("opens at the place, asks which of two places to keep, and offers a place that moved", async ({ page, request }) => {
  const { id, book, chapters } = await voyage(request);
  // The sentences of the chapters, as the kepub numbers them.
  const spanOf = (chapter: number, sentence: number) =>
    page.evaluate(
      async ({ url, sentence }) => {
        const doc = new DOMParser().parseFromString(await (await fetch(url)).text(), "application/xhtml+xml");
        return [...doc.querySelectorAll(".koboSpan")].find((e) => e.textContent!.includes(`sentence ${sentence},`))!.id;
      },
      { url: `/api/reader/${id}/files/${book.sha}/${chapters[chapter - 1].file}`, sentence },
    );
  await page.goto("/");
  const place = (chapter: number, span: string, from: "web" | "kobo", at: string, percent: number): Place => ({
    file: chapters[chapter - 1].file, span, share: null, percent, at, from,
  });
  const web = place(2, await spanOf(2, 25), "web", "2026-12-22T07:12:00Z", 30);
  const kobo = place(3, await spanOf(3, 31), "kobo", "2026-12-21T21:40:00Z", 63);
  const server = await places(page, id, { place: web, otherPlace: kobo, lookupMinutes: 5 });
  await open(page, id);

  const dialog = page.getByRole("dialog", { name: "Two places" });
  await expect(dialog.getByRole("heading", { name: "Your Kobo is further ahead" })).toBeVisible();
  await expect(dialog.locator(".reader-choice")).toHaveText([/Place on the Kobo.*The calm.*63 %/, /Place in this window.*Open water.*30 %/]);
  expect((await shown(page)).map((s) => s.chapter)).toContain(2);
  expect((await shown(page)).map((s) => s.sentence)).toContain(25);
  await page.keyboard.press("ArrowRight");
  await still(page);
  expect((await shown(page)).map((s) => s.sentence), "no turning behind the question").toContain(25);

  await dialog.getByRole("button", { name: /Place on the Kobo/ }).click();
  await expect(dialog).toBeHidden();
  expect(server.chosen).toEqual([{ keep: "otherPlace", otherAt: kobo.at }]);
  // A Kobo place opens the page with the end of the sentence before it.
  await expect.poll(async () => (await shown(page)).map((s) => `${s.chapter}:${s.sentence}`)).toContain("3:30");
  await still(page);
  expect(server.reports, "going to a place is not reading it").toEqual([]);

  // The place moves elsewhere while the window is open.
  const moved = place(4, await spanOf(4, 7), "kobo", "2030-01-01T10:00:00Z", 80);
  server.places = { place: moved, otherPlace: null, lookupMinutes: 5 };
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(page.getByText("Your Kobo moved to 80 %")).toBeVisible();
  expect((await shown(page))[0].chapter, "never jumps by itself").toBe(3);
  await page.getByRole("button", { name: "Go there" }).click();
  await expect.poll(async () => (await shown(page)).map((s) => `${s.chapter}:${s.sentence}`)).toContain("4:6");
  await expect(page.getByText("Your Kobo moved to 80 %")).toBeHidden();
});

test("text and page settings reach the page and stay on this device", async ({ page, request }) => {
  const { id } = await voyage(request);
  await places(page, id);
  await open(page, id);
  expect(await inPage(page, "font-size")).toBe("19px");
  expect(await inPage(page, "background-color")).toBe("rgb(255, 253, 249)");

  await page.getByRole("button", { name: "Text and page" }).click();
  const set = page.getByRole("complementary", { name: "Text and page" });
  await set.getByRole("button", { name: "Dark" }).click();
  await set.getByRole("button", { name: "Larger text" }).click();
  await set.getByRole("button", { name: "Larger text" }).click();
  await expect.poll(() => inPage(page, "background-color")).toBe("rgb(31, 30, 27)");
  await expect.poll(() => inPage(page, "font-size")).toBe("21px");
  await set.getByRole("button", { name: "Whole window" }).click();
  await expect(page.locator(".reader")).toHaveAttribute("data-window", "full");
  expect((await page.locator(".reader-book").boundingBox())!).toEqual({ x: 0, y: 0, width: 1440, height: 900 });

  await page.reload();
  await expect.poll(() => inPage(page, "font-size").catch(() => "")).toBe("21px");
  expect(await inPage(page, "background-color")).toBe("rgb(31, 30, 27)");
  await expect(page.locator(".reader")).toHaveAttribute("data-window", "full");
});

test("on a phone: one page, taps and swipes, panels from the bottom", async ({ browser, request, baseURL }) => {
  const { id } = await voyage(request);
  const context = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  const page = await context.newPage();
  await places(page, id);
  await open(page, id);
  await expect(page.locator(".reader-heads span")).toHaveText(["Setting out"]);
  expect((await folios(page))[0]).toMatch(/^1 of \d+$/);
  expect(await inPage(page, "font-size")).toBe("18px");

  const tap = async (x: number, y: number) => {
    await page.touchscreen.tap(x, y);
    await still(page);
  };
  await tap(360, 420);
  expect((await folios(page))[0]).toMatch(/^2 of /);
  await tap(30, 420);
  expect((await folios(page))[0]).toMatch(/^1 of /);
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "off");
  await tap(195, 420);
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "on");

  await page.getByRole("button", { name: "Contents" }).tap();
  const list = page.getByRole("complementary", { name: "Contents" });
  const b = (await list.boundingBox())!;
  expect(b.x).toBe(8);
  expect(b.width).toBe(374);
  expect(b.y + b.height).toBe(836);
  await list.getByRole("button", { name: /Open water/ }).tap();
  await expect(list).toBeHidden();
  await expect(page.getByRole("button", { name: "Back to your place" })).toBeVisible();
  // Nothing pushes the page sideways.
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await context.close();
});

test("reports wait without a connection and arrive when it is back", async ({ page, request }) => {
  const { id, book, chapters } = await voyage(request);
  const server = await places(page, id);
  await open(page, id);
  server.offline = true;
  await turn(page);
  await expect(page.getByText("Your place is kept here")).toBeVisible();
  const stored = () => page.evaluate(() => JSON.parse(localStorage.getItem("bookserver.reader.reports") ?? "[]"));
  expect(await stored()).toMatchObject([{ bookId: id, report: { file: chapters[0].file, page: 2 } }]);
  // Reading goes on: the next chapter comes without the connection to the place calls.
  await turn(page);
  expect((await shown(page))[0]).toMatchObject({ chapter: 2, sentence: 1 });

  server.offline = false;
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await expect.poll(stored).toEqual([]);
  await expect(page.getByText("Your place is kept here")).toBeHidden();
  // The newest page follows with the next report, at most 10 s after the one before.
  await expect.poll(() => server.reports.at(-1), { timeout: 15_000 }).toMatchObject({ file: chapters[1].file, page: 1 });
});

test("says so when there is no readable book", async ({ page }) => {
  await page.goto("/read/987654");
  await expect(page.getByRole("alert")).toContainText("This book cannot be read here");
  await expect(page.getByRole("link", { name: "Go to the book page" })).toHaveAttribute("href", "/books/987654");
});

test("the last page offers Finished, which is reported once", async ({ page, request }) => {
  const { id, book, chapters } = await voyage(request);
  const server = await places(page, id, {
    place: { file: chapters[3].file, span: "", share: 0.999999, percent: 99, at: "2026-12-22T07:00:00Z", from: "web" },
    otherPlace: null,
    lookupMinutes: 5,
  });
  await open(page, id);
  await expect(page.getByText("The end.")).toBeVisible();
  await page.getByRole("button", { name: "Finished" }).click();
  await expect.poll(() => server.reports).toMatchObject([{ file: chapters[3].file, finished: true, lookup: false }]);
  await expect(page.getByRole("link", { name: "Rate it in Review" })).toHaveAttribute("href", "/review");
});

test("a tap with text selected puts the selection away and turns no page", async ({ page, request }) => {
  const { id } = await voyage(request);
  await places(page, id);
  await open(page, id);
  await turn(page);
  const before = await shown(page);
  await page.evaluate((sentence) => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const doc = frame.contentDocument!;
    const span = [...doc.querySelectorAll(".koboSpan")].find((e) => e.textContent!.includes(`sentence ${sentence},`))!;
    const range = doc.createRange();
    range.selectNodeContents(span);
    doc.getSelection()!.removeAllRanges();
    doc.getSelection()!.addRange(range);
  }, before.find((s) => s.starts)!.sentence);
  const bar = page.getByRole("toolbar", { name: "Selected text" });
  await expect(bar).toBeVisible();
  await expect(page.locator(".reader-folios")).toBeHidden();

  const box = (await page.locator(".reader-box").boundingBox())!;
  await page.mouse.click(box.x + box.width - 40, box.y + box.height / 2);
  await still(page);
  await expect(bar).toBeHidden();
  expect(await shown(page), "the tap only put the selection away").toEqual(before);
});

test("a jump asked for while the two-places question is open waits for the answer", async ({ page, request }) => {
  const { id, chapters } = await voyage(request);
  const at = (chapter: number, percent: number, from: "web" | "kobo", when: string): Place => ({
    file: chapters[chapter - 1].file, span: "", share: 0, percent, at: when, from,
  });
  const server = await places(page, id, {
    place: at(2, 26, "web", "2026-12-22T07:12:00Z"),
    otherPlace: at(3, 51, "kobo", "2026-12-21T21:40:00Z"),
    lookupMinutes: 5,
  });
  await open(page, id);
  const dialog = page.getByRole("dialog", { name: "Two places" });
  await expect(dialog).toBeVisible();

  // As a search link does it by itself: past the question's shade.
  await page.getByRole("button", { name: "Contents" }).dispatchEvent("click");
  await page.getByRole("button", { name: /Landfall/ }).dispatchEvent("click");
  await still(page);
  expect((await shown(page))[0].chapter, "not before the answer").toBe(2);

  await dialog.getByRole("button", { name: /Place on the Kobo/ }).click();
  await expect.poll(async () => (await shown(page))[0]?.chapter).toBe(4);
  await expect(page.getByRole("button", { name: "Back to your place" })).toBeVisible();
  await page.getByRole("button", { name: "Back to your place" }).click();
  await expect.poll(async () => (await shown(page))[0]?.chapter, "back is the chosen place").toBe(3);
  expect(server.reports, "nothing was read").toEqual([]);
});

test("Finished arrives after reading to the end, also in the millisecond of the report before it", async ({ page, request }) => {
  const { id, chapters } = await voyage(request);
  const server = await places(page, id, {
    place: { file: chapters[3].file, span: "", share: 0, percent: 75, at: "2026-12-22T07:00:00Z", from: "web" },
    otherPlace: null,
    lookupMinutes: 5,
  });
  await open(page, id);
  while (!(await page.getByText("The end.").isVisible())) await turn(page);
  await page.waitForTimeout(1100); // a second of reading is still to be told
  await page.evaluate(() => {
    const now = Date.now();
    Date.now = () => now;
  });
  await page.getByRole("button", { name: "Finished", exact: true }).click();
  await expect.poll(() => server.reports.at(-1)).toMatchObject({ file: chapters[3].file, finished: true });
  expect(server.reports.at(-2)).toMatchObject({ finished: false, at: server.reports.at(-1)!.at });
});

test("a jump to a chapter that does not load is no lookup: the page stays the place", async ({ page, request }) => {
  const { id, chapters } = await voyage(request);
  const server = await places(page, id);
  await page.route(`**/files/**/${chapters[2].file.split("/").at(-1)}`, (r) => r.abort("internetdisconnected"));
  await open(page, id);
  await page.getByRole("button", { name: "Contents" }).click();
  await page.getByRole("complementary", { name: "Contents" }).getByRole("button", { name: /The calm/ }).click();
  await expect(page.getByText("This chapter is not loaded yet.")).toBeVisible();
  await page.getByRole("button", { name: "OK" }).click();
  await expect(page.getByText("Looking something up")).toBeHidden();
  await turn(page);
  await expect.poll(() => server.reports.at(-1)).toMatchObject({ file: chapters[0].file, page: 2, lookup: false });
});

test("the slider's keys move the place, as a lookup, and turn no page", async ({ page, request }) => {
  const { id } = await voyage(request);
  const server = await places(page, id);
  await open(page, id);
  const slider = page.getByRole("slider");
  const value = async () => Number(await slider.getAttribute("aria-valuenow"));
  await slider.focus();
  const first = await value();
  let before = first;
  for (const key of ["ArrowRight", "ArrowRight", "ArrowRight", "ArrowRight"]) {
    await page.keyboard.press(key);
    await expect.poll(value).toBeGreaterThan(before);
    before = await value();
  }
  await expect(page.getByText("Looking something up")).toBeVisible();
  await page.keyboard.press("ArrowLeft");
  await expect.poll(value).toBeLessThan(before);
  await page.keyboard.press("End");
  await expect.poll(value).toBe(100);
  await page.keyboard.press("Home");
  await expect.poll(value).toBe(first);
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "on");
  expect(server.reports).toEqual([]);
});

test("a smaller window shows one page, a wider one two again, at the same place", async ({ page, request }) => {
  const { id } = await voyage(request);
  await places(page, id);
  await open(page, id);
  await turn(page);
  await turn(page);
  const sentence = (s: { chapter: number; sentence: number }) => `${s.chapter}.${s.sentence}`;
  const before = (await shown(page)).map(sentence);
  await expect(page.locator(".reader")).toHaveAttribute("data-columns", "2");

  // Two pages of 18 em at 1100 px would be cramped: one page with a readable line.
  await page.setViewportSize({ width: 1100, height: 800 });
  await expect(page.locator(".reader")).toHaveAttribute("data-columns", "1");
  await expect(page.locator(".reader")).toHaveAttribute("data-window", "full");
  await expect.poll(async () => (await folios(page))[0]).toMatch(/^\d+ of \d+$/);
  await still(page);
  const one = (await shown(page)).map(sentence);
  expect(before, "the sentence at the top stays on screen").toContain(one[0]);
  const line = await page.evaluate(() => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const body = frame.contentWindow!.getComputedStyle(frame.contentDocument!.body);
    return parseFloat(body.columnWidth) / parseFloat(body.fontSize);
  });
  expect(line).toBeLessThanOrEqual(36.1);
  await page.mouse.click(550, 400); // turning hid the bars
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "on");
  await page.getByRole("button", { name: "Text and page" }).click();
  await expect(page.getByRole("group", { name: "Window" })).toHaveCount(0);
  await page.keyboard.press("Escape");

  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(page.locator(".reader")).toHaveAttribute("data-columns", "2");
  await expect(page.locator(".reader")).toHaveAttribute("data-window", "book");
  await expect.poll(async () => (await folios(page)).length).toBe(2);
  await still(page);
  expect((await shown(page)).map(sentence)).toContain(one[0]);

  // Larger text needs more room for two pages.
  await page.setViewportSize({ width: 1300, height: 900 });
  await expect(page.locator(".reader")).toHaveAttribute("data-columns", "2");
  await page.getByRole("button", { name: "Text and page" }).click();
  for (let i = 0; i < 4; i++) await page.getByRole("button", { name: "Larger text" }).click();
  await expect(page.locator(".reader")).toHaveAttribute("data-columns", "1");
});

test("goes fullscreen with the button or F, and back", async ({ page, request }) => {
  const { id } = await voyage(request);
  await places(page, id);
  await open(page, id);
  const fs = () => page.evaluate(() => !!document.fullscreenElement);
  await page.getByRole("button", { name: "Fullscreen", exact: true }).click();
  await expect.poll(fs).toBe(true);
  await expect(page.getByRole("button", { name: "Leave fullscreen" })).toBeVisible();
  await page.getByRole("button", { name: "Leave fullscreen" }).click();
  await expect.poll(fs).toBe(false);
  await page.keyboard.press("f");
  await expect.poll(fs).toBe(true);
  await page.keyboard.press("f");
  await expect.poll(fs).toBe(false);
  await expect(page.getByRole("button", { name: "Fullscreen", exact: true })).toBeVisible();
});

test("a phone or iPad turned sideways and back keeps the place, and nothing runs off the screen", async ({ browser, request, baseURL }) => {
  const { id } = await voyage(request);
  const context = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  const page = await context.newPage();
  await places(page, id);
  await open(page, id);
  await page.touchscreen.tap(360, 420);
  await page.touchscreen.tap(360, 420);
  await still(page);
  const top = (await shown(page))[0];

  const sideways = async (width: number, height: number) => {
    await page.setViewportSize({ width, height });
    await expect.poll(async () => (await shown(page)).map((s) => s.id)).toContain(top.id);
    await still(page);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
    // The text gets nearly all of a low window.
    const box = (await page.locator(".reader-box").boundingBox())!;
    return { box, columns: await page.locator(".reader").getAttribute("data-columns") };
  };
  const phone = await sideways(844, 390);
  expect(phone.columns).toBe("1");
  expect(phone.box.height).toBeGreaterThanOrEqual(330);
  // A panel stays inside the low window.
  if ((await page.locator(".reader").getAttribute("data-bars")) === "off") await page.touchscreen.tap(422, 195);
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "on");
  await page.getByRole("button", { name: "Text and page" }).tap();
  const set = (await page.getByRole("complementary", { name: "Text and page" }).boundingBox())!;
  expect(set.y).toBeGreaterThanOrEqual(0);
  expect(set.y + set.height).toBeLessThanOrEqual(390);
  await page.keyboard.press("Escape");

  await sideways(390, 844);
  // An 11-inch iPad: one page upright, two sideways.
  expect((await sideways(820, 1180)).columns).toBe("1");
  expect((await sideways(1180, 820)).columns).toBe("2");
  expect((await sideways(820, 1180)).columns).toBe("1");
  await context.close();
});

/**
 * The layer iOS 26 would colour the strip by the notch from: a fixed (or sticky)
 * element at the middle of the top edge, as WebKit looks for it. One as big as
 * the screen keeps the colour iOS first took from it, so it must not be there.
 */
const screenSizedFixedAtTop = (page: Page) =>
  page.evaluate(() => {
    const [w, h] = [innerWidth, innerHeight];
    for (let e = document.elementFromPoint(w / 2, 1); e; e = e.parentElement) {
      const position = getComputedStyle(e).position;
      if (position !== "fixed" && position !== "sticky") continue;
      const r = e.getBoundingClientRect();
      if (Math.abs(r.width - w) < w * 0.1 && Math.abs(r.height - h) < h * 0.1) return e.className || e.tagName;
    }
    return null;
  });

test("the page behind the reader has the paper's colour, for the strip by the iPhone's notch", async ({ page, request }) => {
  const { id } = await voyage(request);
  await places(page, id);
  await asOnHomeNetwork(page);
  await page.goto("/");
  const behind = () =>
    page.evaluate(() => [getComputedStyle(document.documentElement).backgroundColor, getComputedStyle(document.body).backgroundColor]);
  const scrolls = () => page.evaluate(() => getComputedStyle(document.documentElement).overflowY);
  // The rest of the app: its cream paper, not white.
  expect(await behind()).toEqual(["rgb(246, 241, 231)", "rgb(246, 241, 231)"]);
  // iOS keeps a white status bar for a Home Screen app that says it is web-app capable.
  expect(await page.locator('meta[name="apple-mobile-web-app-capable"]').count()).toBe(0);
  expect(await scrolls()).not.toBe("hidden");

  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, id);
  // iOS follows the page's background at once, but not a screen-sized fixed layer.
  expect(await screenSizedFixedAtTop(page)).toBeNull();
  // The page under the reader does not scroll, so the reader stays where it is.
  expect(await scrolls()).toBe("hidden");
  expect(await behind()).toEqual(["rgb(255, 253, 249)", "rgb(255, 253, 249)"]);
  await page.getByRole("button", { name: "Text and page" }).click();
  // With the settings panel open too.
  expect(await screenSizedFixedAtTop(page)).toBeNull();
  await page.getByRole("button", { name: "Dark", exact: true }).click();
  await expect.poll(behind).toEqual(["rgb(31, 30, 27)", "rgb(31, 30, 27)"]);
  await page.getByRole("button", { name: "Sepia", exact: true }).click();
  await expect.poll(behind).toEqual(["rgb(246, 234, 211)", "rgb(246, 234, 211)"]);
  await page.getByRole("button", { name: "Light", exact: true }).click();
  await expect.poll(behind).toEqual(["rgb(255, 253, 249)", "rgb(255, 253, 249)"]);
  expect(await screenSizedFixedAtTop(page)).toBeNull();
  // The open book on a wide screen: no screen-sized fixed layer either, and the
  // page under it is exactly one screen high.
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(page.locator(".reader")).toHaveAttribute("data-window", "book");
  expect(await screenSizedFixedAtTop(page)).toBeNull();
  expect(await page.evaluate(() => document.documentElement.scrollHeight)).toBe(900);
});
