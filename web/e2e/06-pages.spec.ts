// Every page loads in WebKit without errors and without sideways scrolling,
// in a large and in a small Mac window. (Phone widths are not designed for
// yet: at 390 px the top bar is wider than the screen.)
import { expect, test } from "@playwright/test";
import { bookId, watchErrors } from "./helpers";

const PAGES = [
  "/",
  "/library",
  "/library/authors",
  "/library/series",
  "/library/shelves",
  "/highlights",
  "/review",
  "/settings/kobo",
  "/settings/hardcover",
  "/settings/jobs",
  "/settings/activity",
  "/book", // not a page: the not-found page
];

for (const [label, size] of [["1440 px", { width: 1440, height: 900 }], ["1024 px", { width: 1024, height: 700 }]] as const) {
  test(`every page loads cleanly (${label})`, async ({ page, request }) => {
    await page.setViewportSize(size);
    const errors = watchErrors(page);
    const id = await bookId(request, "The Lighthouse Keeper");
    for (const p of [...PAGES, `/books/${id}`]) {
      await page.goto(p);
      await expect(page.locator("main, #root > *").first()).toBeVisible();
      await page.waitForLoadState("networkidle").catch(() => {}); // the event stream never idles; best effort
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow, `${p} scrolls sideways at ${size.width} px`).toBeLessThanOrEqual(0);
    }
    errors.expectNone();
  });
}
