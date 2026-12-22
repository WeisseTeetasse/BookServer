// Search and the web reader, against the real server and a real KEPUB: a hit
// of the app's search, of the book page and of the reader's panel opens at
// exactly its words. The test book's sentences say where they are ("Chapter 2,
// sentence 14, where the sail …"), and each has "sail" once.
import { expect, type APIRequestContext, type Page } from "@playwright/test";
import { addBooks, asOnHomeNetwork, expectKepubs, test, watchErrors } from "./helpers";

async function voyage(request: APIRequestContext) {
  const [id] = await addBooks(request, "voyage.epub");
  await expectKepubs(request, [id]);
  // The text index is built in the background, some seconds after the import.
  await expect
    .poll(async () => (await (await request.get(`/api/books/${id}/text-search?q=landfall+sail`)).json()).indexed, { timeout: 20_000 })
    .toBe(true);
  return id;
}

/** The marked search hit on screen: its words, its sentence, and whether it can be seen. Null while there is none. */
const marked = (page: Page) =>
  page.evaluate(() => {
    const frame = [...document.querySelectorAll<HTMLIFrameElement>(".reader-box iframe")].find((f) => f.style.visibility === "visible");
    const win = frame?.contentWindow as (Window & typeof globalThis) | null | undefined;
    const range = win && ([...(win.CSS.highlights.get("bs-hit") ?? [])][0] as Range | undefined);
    if (!frame || !range) return null;
    const box = range.getBoundingClientRect();
    return {
      words: range.toString(),
      sentence: range.startContainer.parentElement!.closest(".koboSpan")!.textContent!.trim(),
      seen: box.left >= 0 && box.right <= frame.clientWidth + 1 && box.top >= 0 && box.bottom <= frame.clientHeight + 1,
    };
  });

/** "Chapter 3, sentence 47" of a marked hit. */
const where = async (page: Page) => (await marked(page))?.sentence.match(/Chapter \d+, sentence \d+/)?.[0];

test("a passage of the app's search opens the reader at those words", async ({ page, context, request }) => {
  await voyage(request);
  await asOnHomeNetwork(page);
  const errors = watchErrors(page);
  await page.goto("/");
  await page.getByRole("combobox", { name: "Search everything" }).fill('in:"sentence 25,"');
  const passages = page.getByRole("listbox").locator("a.sr-passage");
  await expect(passages).toHaveCount(2);
  const link = passages.nth(1);
  const href = new URL((await link.getAttribute("href"))!, page.url()).searchParams;
  // The cover in the row stays a thumbnail.
  expect(await page.getByRole("listbox").locator(".sr-cv").boundingBox()).toMatchObject({ width: 30, height: 45 });
  // Which chapter the passage is from, as it shows it: "… Chapter 4, sentence 25, …".
  const chapter = /Chapter (\d), sentence 25,/.exec((await link.textContent())!)![1];
  expect(href.get("file")).toContain(".x");

  const [reader] = await Promise.all([context.waitForEvent("page"), link.click()]);
  const readerErrors = watchErrors(reader);
  await expect(reader.getByText("Looking something up")).toBeVisible();
  await expect.poll(() => marked(reader)).toMatchObject({ words: "sentence 25", seen: true });
  expect(await where(reader)).toBe(`Chapter ${chapter}, sentence 25`);
  // The hit has left the address: a reload opens at the place again.
  expect(new URL(reader.url()).search).toBe("");

  await reader.getByRole("button", { name: "Back to your place" }).click();
  await expect.poll(() => marked(reader)).toBeNull();
  await expect(reader.locator(".reader-heads span").last()).toHaveText("Setting out");
  errors.expectNone();
  readerErrors.expectNone();
});

test("of many equal hits in a chapter, the one chosen on the book page is opened", async ({ page, context, request }) => {
  const id = await voyage(request);
  await asOnHomeNetwork(page);
  await page.goto(`/books/${id}?find=sail`);
  const links = page.locator("a.bts-open");
  await expect(links.nth(3)).toBeVisible();
  const link = links.nth(3);
  const href = new URL((await link.getAttribute("href"))!, page.url()).searchParams;
  const match = Number(href.get("match"));
  expect(match, "not the first hit of its chapter, or the test proves little").toBeGreaterThan(0);

  const [reader] = await Promise.all([context.waitForEvent("page"), link.click()]);
  // Every sentence has one "sail", so match n of the chapter is in sentence n + 1.
  await expect.poll(() => marked(reader)).toMatchObject({ words: "sail", seen: true });
  expect(await where(reader)).toBe(`Chapter 1, sentence ${match + 1}`);
});

test("the reader's own search lists the places and steps through them", async ({ page, request }) => {
  const id = await voyage(request);
  await asOnHomeNetwork(page);
  const errors = watchErrors(page);
  await page.goto(`/read/${id}`);
  await expect(page.locator(".reader-box iframe").first()).toBeVisible();
  await page.getByRole("button", { name: "Search", exact: true }).click();
  const panel = page.getByRole("complementary", { name: "Search in this book" });
  const field = panel.getByRole("textbox", { name: "Search in this book" });
  await expect(field).toBeFocused();
  // Two words: each passage opens where they stand together, not at the
  // "sentence" of the line before.
  await field.fill("sentence 47,");
  await expect(panel.getByRole("status")).toHaveText("4 places");
  await expect(panel.locator(".reader-hit small")).toHaveText(["Setting out", "Open water", "The calm", "Landfall"]);

  await panel.locator(".reader-hit").nth(2).click();
  await expect.poll(() => where(page)).toBe("Chapter 3, sentence 47");
  expect(await marked(page)).toMatchObject({ words: "sentence 47", seen: true });
  await expect(panel.locator(".reader-hit").nth(2)).toHaveAttribute("aria-current", "true");

  await field.press("Enter");
  await expect.poll(() => where(page)).toBe("Chapter 4, sentence 47");
  await field.press("Enter");
  await expect.poll(() => where(page)).toBe("Chapter 1, sentence 47");
  await field.press("Shift+Enter");
  await expect.poll(() => where(page)).toBe("Chapter 4, sentence 47");
  await field.press("Escape");
  await expect(panel).toBeHidden();
  errors.expectNone();
});

test("a hit behind the question about two places is opened after the answer", async ({ page, request }) => {
  const id = await voyage(request);
  const book = await (await request.get(`/api/reader/${id}`)).json();
  const found = await (await request.get(`/api/books/${id}/text-search?q=sentence+47`)).json();
  // Without the blank page kepubify puts in front: chapter 1 is chapters[0].
  const chapters = book.chapters.filter((c: { file: string }) => !c.file.includes("titlepage-dummy"));
  const hit = found.items.find((p: { file: string }) => p.file === chapters[1].file);
  const place = (chapter: number, from: "web" | "kobo", percent: number) => ({
    file: chapters[chapter - 1].file,
    span: "", share: 0, percent, at: from === "web" ? "2026-12-22T07:12:00Z" : "2026-12-21T21:40:00Z", from,
  });
  const newest = place(3, "web", 50);
  const kobo = place(4, "kobo", 75);
  await page.route(`**/api/reader/${id}/place`, (r) => r.fulfill({ json: { place: newest, otherPlace: kobo, lookupMinutes: 5 } }));
  await page.route(`**/api/reader/${id}/place/choose`, (r) => r.fulfill({ json: { place: kobo, otherPlace: null, lookupMinutes: 5 } }));
  await asOnHomeNetwork(page);

  await page.goto(`/read/${id}?${new URLSearchParams({ q: "sentence 47", file: hit.file, match: String(hit.match) })}`);
  const dialog = page.getByRole("dialog", { name: "Two places" });
  await expect(dialog).toBeVisible();
  await dialog.getByRole("button", { name: /Place on the Kobo/ }).click();
  await expect.poll(() => where(page)).toBe("Chapter 2, sentence 47");
  expect(await marked(page)).toMatchObject({ words: "sentence 47", seen: true });
  // Back goes to the place that was chosen.
  await page.getByRole("button", { name: "Back to your place" }).click();
  await expect(page.locator(".reader-heads span").last()).toHaveText("Landfall");
});
