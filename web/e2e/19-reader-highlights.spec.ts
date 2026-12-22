// Highlights and notes in the reader window, in WebKit against the real
// server: made from selected text, marked in the page, noted, listed, looked
// up, kept through a gap in the signal and deleted. What is marked is read
// from the page itself, what is saved from the API.
import { expect, type APIRequestContext, type Page } from "@playwright/test";
import type { components } from "../src/api/schema";
import { addBooks, asOnHomeNetwork, expectKepubs, test, watchErrors } from "./helpers";

type Highlight = components["schemas"]["ReaderHighlight"];

/** Words as a reader sees them: line breaks between paragraphs count as one space. */
const words = (s: string) => s.replace(/\s+/g, " ").trim();
const SENTENCE = (n: number) => `Chapter 1, sentence ${n}, where the sail stands full and the water goes by.`;
const NOTE = "Für später: the sail 🌊 über alles";

async function voyage(request: APIRequestContext) {
  const [id] = await addBooks(request, "voyage.epub");
  await expectKepubs(request, [id]);
  return id;
}

const saved = async (request: APIRequestContext, id: number) =>
  ((await (await request.get(`/api/reader/${id}/highlights`)).json()) as { items: Highlight[] }).items;

async function open(page: Page, id: number) {
  await asOnHomeNetwork(page);
  await page.goto(`/read/${id}`);
  await expect(page.locator(".reader-folios span").first()).toHaveText(/^1/);
}

/** Selects whole sentences of the first chapter, from one to another, as a drag would. */
const select = (page: Page, from: number, to = from) =>
  page.evaluate(
    ({ from, to }) => {
      const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
      const doc = frame.contentDocument!;
      const span = (n: number) => [...doc.querySelectorAll(".koboSpan")].find((e) => e.textContent!.includes(`sentence ${n},`))!;
      const range = doc.createRange();
      range.setStart(span(from).firstChild!, 0);
      range.setEnd(span(to).firstChild!, span(to).textContent!.trimEnd().length);
      doc.getSelection()!.removeAllRanges();
      doc.getSelection()!.addRange(range);
    },
    { from, to },
  );

/** The words marked in the page on screen, by kind. */
const marked = (page: Page, kind: "highlight" | "note") =>
  page.evaluate((kind) => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const set = (frame.contentWindow as unknown as { CSS: typeof CSS }).CSS.highlights.get(`bs-${kind}`);
    return set ? [...set].map((r) => (r as Range).toString().replace(/\s+/g, " ").trim()) : [];
  }, kind);

/** Where on the screen the first line of a sentence starts. */
async function at(page: Page, sentence: number) {
  const box = await page.evaluate((n) => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible")!;
    const span = [...frame.contentDocument!.querySelectorAll(".koboSpan")].find((e) => e.textContent!.includes(`sentence ${n},`))!;
    const line = span.getClientRects()[0];
    const f = frame.getBoundingClientRect();
    return { x: f.x + line.x + Math.min(30, line.width / 2), y: f.y + line.y + line.height / 2 };
  }, sentence);
  return box;
}

/** The window hides its bars while text is selected; a click in the gutter brings them back. */
async function showBars(page: Page) {
  await page.mouse.click(720, 450);
  await expect(page.locator(".reader")).toHaveAttribute("data-bars", "on");
}

const selectionBar = (page: Page) => page.getByRole("toolbar", { name: "Selected text" });
const markBar = (page: Page) => page.getByRole("toolbar", { name: "Highlight" });
const folios = (page: Page) => page.locator(".reader-folios span").allTextContents();
const still = (page: Page) => page.waitForTimeout(250); // a page turn slides for 180 ms

test("highlights text, adds a note, lists it, looks it up and deletes it", async ({ page, request }) => {
  const id = await voyage(request);
  const errors = watchErrors(page);
  await open(page, id);

  // Across a paragraph's end: sentences are six to a paragraph.
  await select(page, 6, 7);
  await expect(selectionBar(page)).toBeVisible();
  // The bar takes the place of the page numbers and the bottom bar.
  await expect(page.locator(".reader-folios")).toBeHidden();
  await expect(page.locator(".reader-bottom")).toBeHidden();
  await selectionBar(page).getByRole("button", { name: "Highlight" }).click();
  await expect(selectionBar(page)).toBeHidden();
  const both = `${SENTENCE(6)} ${SENTENCE(7)}`;
  await expect.poll(async () => (await saved(request, id)).map((h) => [words(h.text), h.source, h.chapterTitle])).toEqual([[both, "web", "Setting out"]]);
  await expect.poll(() => marked(page, "highlight")).toEqual([both]);
  expect(await folios(page), "no page was turned").toEqual(["1", "2"]);

  // A click on the mark opens its bar, and turns no page.
  const spot = await at(page, 6);
  await page.mouse.click(spot.x, spot.y);
  await expect(markBar(page)).toBeVisible();
  await markBar(page).getByRole("button", { name: "Add note" }).click();
  const dialog = page.getByRole("dialog", { name: "Note" });
  // The words as they are: no style of another page (the Highlights page's quote marks).
  expect(await dialog.locator("blockquote").evaluate((e) => getComputedStyle(e, "::before").content)).toBe("none");
  await dialog.getByRole("textbox").fill(NOTE);
  // Beside the window: the words stay, and so do the keys.
  await page.mouse.click(40, 450);
  await page.keyboard.press("ArrowRight");
  await still(page);
  await expect(dialog.getByRole("textbox")).toHaveValue(new RegExp(`^${NOTE}`));
  expect(await folios(page)).toEqual(["1", "2"]);
  await dialog.getByRole("textbox").fill(NOTE);
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog).toBeHidden();
  await expect.poll(() => marked(page, "note")).toEqual([both]);
  expect(await marked(page, "highlight")).toEqual([]);
  expect((await saved(request, id)).map((h) => [h.kind, h.note])).toEqual([["note", NOTE]]);

  // The panel: go elsewhere, then back by the entry. The first click only
  // puts the mark's bar away.
  await page.mouse.click(720, 450);
  await showBars(page);
  await page.getByRole("button", { name: "Contents" }).click();
  await page.getByRole("complementary", { name: "Contents" }).getByRole("button", { name: /The calm/ }).click();
  await expect(page.getByText("Looking something up")).toBeVisible();
  await page.getByRole("button", { name: "Back to your place" }).click();
  await turnTo(page, "End");
  await showBars(page);
  await page.getByRole("button", { name: "Highlights" }).click();
  const panel = page.getByRole("complementary", { name: "Highlights" });
  await expect(panel.locator(".reader-hl-hit small")).toHaveText(["Setting out · Web reader"]);
  await expect(panel.locator(".reader-hl-hit i")).toHaveText(NOTE);
  await panel.locator(".reader-hl-hit").click();
  await expect.poll(() => folios(page)).toEqual(["1", "2"]);
  await expect.poll(() => marked(page, "note")).toEqual([both]);
  await panel.getByRole("button", { name: "Close panel" }).click();
  await expect(panel).toBeHidden();

  // The server's place for it is the same words.
  await page.reload();
  await expect.poll(() => marked(page, "note").catch(() => [])).toEqual([both]);

  await page.goto("/highlights");
  await expect(page.getByText(/· Web reader$/)).toBeVisible();

  await page.goto(`/read/${id}`);
  await expect.poll(() => marked(page, "note").catch(() => [])).toEqual([both]);
  const again = await at(page, 6);
  await page.mouse.click(again.x, again.y);
  await markBar(page).getByRole("button", { name: "Delete" }).click();
  await expect.poll(() => marked(page, "note")).toEqual([]);
  await expect.poll(async () => (await saved(request, id)).length).toBe(0);
  errors.expectNone();
});

async function turnTo(page: Page, key: string) {
  const before = JSON.stringify(await folios(page));
  await page.keyboard.press(key);
  await expect.poll(async () => JSON.stringify(await folios(page))).not.toBe(before);
  await still(page);
}

test("a click beside the page, Escape and a page turn put the bars away", async ({ page, request }) => {
  const id = await voyage(request);
  await open(page, id);
  const bars = page.locator(".reader");

  // A click beside the text puts the selection away and turns no page.
  await select(page, 2);
  await expect(selectionBar(page)).toBeVisible();
  await page.mouse.click(15, 450);
  await expect(selectionBar(page)).toBeHidden();
  await still(page);
  expect(await folios(page)).toEqual(["1", "2"]);

  // Escape with the focus in the window: after Copy, say.
  await select(page, 2);
  await selectionBar(page).getByRole("button", { name: "Highlight" }).click();
  await expect.poll(() => marked(page, "highlight")).toEqual([SENTENCE(2)]);
  const spot = await at(page, 2);
  await page.mouse.click(spot.x, spot.y);
  await markBar(page).getByRole("button", { name: "Copy" }).click();
  await expect(page.getByText("Copied")).toBeVisible();
  const before = await bars.getAttribute("data-bars");
  await page.keyboard.press("Escape");
  await expect(markBar(page)).toBeHidden();
  await expect(bars).toHaveAttribute("data-bars", before!);

  // Arrow keys turn the page; the words selected stay behind.
  await select(page, 3);
  await expect(selectionBar(page)).toBeVisible();
  await turnTo(page, "ArrowRight");
  await expect(selectionBar(page)).toBeHidden();
});

test("a highlight made without signal waits and arrives once", async ({ page, context, request }) => {
  const id = await voyage(request);
  await open(page, id);
  await context.setOffline(true);
  await select(page, 4);
  await selectionBar(page).getByRole("button", { name: "Highlight" }).click();
  await expect.poll(() => marked(page, "highlight")).toEqual([SENTENCE(4)]);
  await showBars(page);
  await page.getByRole("button", { name: "Highlights" }).click();
  const panel = page.getByRole("complementary", { name: "Highlights" });
  await expect(panel.getByText("Not on the server yet")).toBeVisible();
  expect(await saved(request, id)).toEqual([]);

  await context.setOffline(false);
  await expect(panel.getByText("Not on the server yet")).toBeHidden({ timeout: 15_000 });
  expect((await saved(request, id)).map((h) => words(h.text))).toEqual([SENTENCE(4)]);
  expect(await marked(page, "highlight")).toEqual([SENTENCE(4)]);
});

test("on a phone: by finger, the panel from the bottom, dark paper", async ({ browser, request, baseURL }) => {
  const id = await voyage(request);
  const context = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  await context.addInitScript(() => localStorage.setItem("bookserver.reader.look", JSON.stringify({ paper: "dark" })));
  const page = await context.newPage();
  const errors = watchErrors(page);
  await open(page, id);

  await select(page, 2);
  await selectionBar(page).getByRole("button", { name: "Note" }).tap();
  const dialog = page.getByRole("dialog", { name: "Note" });
  await dialog.getByRole("textbox").fill(NOTE);
  await dialog.getByRole("button", { name: "Save" }).tap();
  await expect.poll(() => marked(page, "note")).toEqual([SENTENCE(2)]);
  await expect.poll(async () => (await saved(request, id)).map((h) => h.note)).toEqual([NOTE]);

  const spot = await at(page, 2);
  await page.touchscreen.tap(spot.x, spot.y);
  await expect(markBar(page)).toBeVisible();
  // The bar is in the window and uses the paper's colours.
  const box = (await markBar(page).boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(390);
  expect(box.y + box.height).toBeLessThanOrEqual(844);
  expect(await markBar(page).evaluate((e) => getComputedStyle(e).backgroundColor)).toBe("rgb(31, 30, 27)");
  await page.touchscreen.tap(195, 120);
  await still(page);

  // A tap on the page put the bar away without turning.
  await expect(markBar(page)).toBeHidden();
  expect((await folios(page))[0]).toMatch(/^1 of /);

  await page.touchscreen.tap(195, 420); // the bars back
  await page.getByRole("button", { name: "Highlights" }).tap();
  const panel = page.getByRole("complementary", { name: "Highlights" });
  const sheet = (await panel.boundingBox())!;
  expect([sheet.x, sheet.width, sheet.y + sheet.height]).toEqual([8, 374, 836]);
  await panel.locator(".reader-hl-hit").tap();
  await expect(panel).toBeHidden();
  await expect(page.getByRole("button", { name: "Back to your place" })).toBeVisible();

  const again = await at(page, 2);
  await page.touchscreen.tap(again.x, again.y);
  await markBar(page).getByRole("button", { name: "Delete" }).tap();
  await expect.poll(async () => (await saved(request, id)).length).toBe(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  errors.expectNone();
  await context.close();
});
