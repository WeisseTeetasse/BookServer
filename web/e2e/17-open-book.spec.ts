// "Open book": under the cover in a wide window, under the author on a phone,
// where its right edge follows the text above it. Text widths need a real browser.
import { expect, type Locator, type Page } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

const box = async (l: Locator) => (await l.boundingBox())!;

/** The right edge of the text itself, not of its box. */
const textRight = (l: Locator) =>
  l.evaluate((el) => {
    const r = document.createRange();
    r.selectNodeContents(el);
    return Math.max(...[...r.getClientRects()].map((x) => x.right));
  });

/** Opens a book's page with another title and author, for this page only. */
async function open(page: Page, id: number, title: string, authors: string[]) {
  await page.route(new RegExp(`/api/books/${id}$`), async (r) => {
    const b = await (await r.fetch()).json();
    await r.fulfill({ json: { ...b, title, publishedDate: "2021", authors: authors.map((name, i) => ({ id: i + 1, name })) } });
  });
  await page.goto(`/books/${id}`);
  await expect(page.getByRole("heading", { level: 1, name: title })).toBeVisible();
}

const button = (page: Page) => page.getByRole("link", { name: "Open book" });

for (const [what, title, authors, like] of [
  ["the author line", "The Tower of the Tyrant", ["J. T. Greathouse"], ".bp-by"],
  ["the longest line of two authors", "The Rift", ["Douglas E. Richards", "Joshua T. Calvert"], ".bp-by"],
  ["the title when the author is short", "Slewfoot: A Tale of Bewitchery", ["Brom"], "h1"],
] as const) {
  test(`on a phone it ends flush with ${what}`, async ({ page, request }) => {
    const [id] = await addBooks(request, "lighthouse.epub");
    await page.setViewportSize({ width: 390, height: 844 });
    await open(page, id, title, [...authors]);
    const b = await box(button(page));
    const by = await box(page.locator(".bp-by"));
    expect(b.x).toBeCloseTo(by.x, 0);
    expect(b.y).toBeGreaterThanOrEqual(by.y + by.height);
    expect(Math.abs(b.x + b.width - (await textRight(page.locator(`.bp-head ${like}`))))).toBeLessThanOrEqual(1);
    expect(b.height).toBeGreaterThanOrEqual(44);
  });
}

test("on a phone it keeps its words on one line when author and title are short", async ({ page, request }) => {
  const [id] = await addBooks(request, "lighthouse.epub");
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, id, "Spin", ["Bo"]);
  expect((await box(button(page))).width).toBe(140);
  // The smallest phones have less room than that beside the cover; the words still fit.
  await page.setViewportSize({ width: 320, height: 700 });
  const b = await box(button(page));
  const head = await box(page.locator(".bp-head"));
  expect(b.x + b.width).toBeLessThanOrEqual(head.x + head.width);
  expect(await button(page).evaluate((el) => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight)).toBe(true);
});

test("in a wide window it is as wide as the cover, under it, and opens the reader in a new window", async ({ page, request }) => {
  const [id] = await addBooks(request, "lighthouse.epub");
  expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "reading" } })).ok()).toBeTruthy();
  const errors = watchErrors(page);
  for (const width of [1440, 768]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(`/books/${id}`);
    const b = await box(button(page));
    const cover = await box(page.locator(".bp-cover"));
    expect(b.width, `${width} px`).toBeCloseTo(cover.width, 0);
    expect(b.x, `${width} px`).toBeCloseTo(cover.x, 0);
    expect(b.y, `${width} px`).toBeGreaterThanOrEqual(cover.y + cover.height);
    // Nothing below runs into it.
    const next = page.locator(".bp-sec").first();
    if (await next.count()) expect((await box(next)).y, `${width} px`).toBeGreaterThanOrEqual(b.y + b.height);
  }
  const [reader] = await Promise.all([page.waitForEvent("popup"), button(page).click()]);
  await expect(reader).toHaveURL(new RegExp(`/read/${id}$`));
  await expect(page).toHaveURL(new RegExp(`/books/${id}$`));
  errors.expectNone();
});
