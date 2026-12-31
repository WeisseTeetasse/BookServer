// A widget's row of covers fills the card: books that don't fit are cut off at
// the right edge and reached by scrolling the row; when all fit, none is cut.
import { expect, type Page } from "@playwright/test";
import { addBooks, test } from "./helpers";

const COVER = '<svg xmlns="http://www.w3.org/2000/svg" width="200" height="300"><rect width="200" height="300" fill="#456"/></svg>';

const list = (n: number) => ({
  source: { key: "list:1", kind: "list", name: "Up Next", booksCount: n, ranked: true, own: true },
  total: n,
  owned: 0,
  books: Array.from({ length: n }, (_, i) => ({
    position: i + 1,
    hardcoverBookId: i + 1,
    title: `Book ${i + 1}`,
    authors: ["Ada Example"],
    imageUrl: "/fake-cover.svg",
  })),
});

/** A Hardcover list of n books in a widget w twelfths wide. Only this page sees it. */
async function show(page: Page, n: number, w: number) {
  const items = [{ id: "u", type: "hclist", w, h: 4, opts: { source: "" } }];
  // A widget alone in its row fills it: a neighbour keeps the list at its width.
  if (w < 12) items.push({ id: "s", type: "streak", w: 12 - w, h: 4, opts: { source: "" } });
  await page.route("**/fake-cover.svg", (r) => r.fulfill({ contentType: "image/svg+xml", body: COVER }));
  await page.route("**/api/home/hardcover-list?*", (r) => r.fulfill({ json: list(n) }));
  await page.route("**/api/prefs/web.home.layout", (r) =>
    r.fulfill({ json: { key: "web.home.layout", updatedAt: "2026-12-22T00:00:00Z", value: { version: 3, items } } }),
  );
  await page.goto("/");
  await expect(page.locator(".strip-item")).toHaveCount(n);
}

/** Where the covers are, relative to the card they are in. */
const measure = (page: Page) =>
  page.locator(".strip").evaluate((strip) => {
    const card = strip.closest(".w-body")!.getBoundingClientRect();
    const covers = [...strip.querySelectorAll(".bc")].map((c) => c.getBoundingClientRect());
    return {
      width: card.width,
      stripLeft: strip.getBoundingClientRect().left - card.left,
      stripRight: card.right - strip.getBoundingClientRect().right,
      rows: new Set(covers.map((c) => Math.round(c.top))).size,
      cut: covers.filter((c) => c.left < card.right - 1 && c.right > card.right + 1).length,
      firstLeft: covers[0].left - card.left,
      lastRight: card.right - covers[covers.length - 1].right, // negative: past the card's edge
      scrollable: strip.scrollWidth - strip.clientWidth,
    };
  });

// [window width, widget width, books]: more books than fit.
for (const [width, w, n] of [[1440, 4, 7], [1440, 6, 7], [1440, 12, 20], [390, 12, 7]]) {
  test(`books that don't fit are cut off at the edge (${width} px, width ${w})`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await show(page, n, w);
    const before = await measure(page);
    expect(before.rows).toBe(1);
    expect(before.stripLeft, "the row starts at the card's edge").toBeCloseTo(0, 0);
    expect(before.stripRight, "the row ends at the card's edge").toBeCloseTo(0, 0);
    expect(before.cut, "one cover crosses the edge").toBe(1);

    // Scrolled to the end, the last book is whole, with the card's padding after it.
    await page.locator(".strip").evaluate((el) => (el.scrollLeft = el.scrollWidth));
    const after = await measure(page);
    expect(after.lastRight).toBeGreaterThanOrEqual(width < 600 ? 15 : 19);
    expect(after.scrollable).toBeGreaterThan(0);
  });
}

for (const [width, w, n] of [[1440, 4, 2], [1440, 6, 3], [390, 12, 1]]) {
  test(`when all books fit, none is cut off (${width} px, width ${w})`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await show(page, n, w);
    const m = await measure(page);
    expect(m.cut).toBe(0);
    expect(m.lastRight).toBeGreaterThanOrEqual(0);
    expect(m.scrollable).toBe(0);
  });
}

// Books not in the library are no links: the row itself takes the focus.
test("the keyboard reaches the last book of a list, also without any link in it", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await show(page, 12, 6);
  const strip = page.locator(".strip");
  for (let i = 0; i < 40 && !(await strip.evaluate((el) => el === document.activeElement)); i++) await page.keyboard.press("Alt+Tab");
  await expect(strip).toBeFocused();
  await expect(async () => {
    await page.keyboard.down("ArrowRight"); // held: every further "down" is a key repeat
    expect((await measure(page)).lastRight).toBeGreaterThanOrEqual(0);
  }).toPass({ timeout: 10_000, intervals: [100] });
  await page.keyboard.up("ArrowRight");
});

test("while arranging, the keyboard opens no book", async ({ page, request }) => {
  await addBooks(request, "lighthouse.epub");
  const items = [{ id: "r", type: "recent", w: 12, h: 4, opts: {} }];
  await page.route("**/api/prefs/web.home.layout", (r) =>
    r.fulfill({ json: { key: "web.home.layout", updatedAt: "2026-12-22T00:00:00Z", value: { version: 3, items } } }),
  );
  await page.goto("/");
  const book = page.locator(".strip-item").first();
  await book.focus();
  await expect(book).toBeFocused();
  await page.getByRole("button", { name: "Arrange" }).click();
  await book.evaluate((el: HTMLElement) => el.focus());
  await expect(book).not.toBeFocused();
  await page.getByRole("button", { name: "Done" }).first().click();
  await book.focus();
  await expect(book).toBeFocused();
});
