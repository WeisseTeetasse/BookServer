// Every page loads in WebKit without errors and without sideways scrolling,
// in a large and a small Mac window, on a tablet and on phones.
import { expect, type Locator, type Page } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

const heading = (name: string, level = 1) => (page: Page) => page.getByRole("heading", { level, name, exact: true });
const text = (t: string) => (page: Page) => page.getByText(t, { exact: true }).first();

/**
 * Each page with something it shows only once its own data has arrived: what
 * the test put there, or the page's empty state. The shell and most headings
 * are there before that, also when the page is stuck loading.
 */
const PAGES: [path: string, ready: (page: Page) => Locator][] = [
  ["/", (page) => page.locator(".lw-grid").getByText("The Lighthouse Keeper", { exact: true }).first()],
  ["/library", text("The Lighthouse Keeper")],
  ["/library/authors", text("Ada Example")],
  ["/library/series", text("Coast Stories")],
  ["/library/shelves", text("Sea Books")],
  ["/highlights", text("No highlights yet")],
  ["/stats", heading("0 books finished", 2)],
  ["/stats/recap", text("No reading was logged and no book was finished.")],
  ["/stats/year", (page) => page.locator(".sx-days")],
  ["/stats/year?year=0", (page) => page.locator(".sx")],
  ["/stats/habits", (page) => page.locator(".sx-card").first()], // its headings depend on what earlier tests read
  ["/stats/books", (page) => page.locator(".sx-card").first()],
  ["/stats/taste", (page) => page.locator(".sx-card").first()],
  ["/stats/goal", heading("No books finished", 2)],
  ["/review", heading("All caught up", 2)],
  ["/settings/kobo", heading("No Kobo yet", 2)],
  ["/settings/hardcover", heading("Two-way sync", 2)],
  ["/settings/jobs", (page) => page.locator(".task-name").getByText("KEPUB conversion", { exact: true })],
  ["/settings/activity", (page) => page.locator(".log-main").first()],
  ["/book", text("This page does not exist.")], // not a page: the not-found page
];

/** Placeholders shown while something is still loading (widgets have their own). */
const loaders = (page: Page) => page.locator('[class*="-loading"]').or(page.getByText(/^Loading\b.*…$/));

for (const [label, size] of [["1440 px", { width: 1440, height: 900 }], ["1024 px", { width: 1024, height: 700 }], ["tablet, 768 px", { width: 768, height: 1024 }], ["phone, 390 px", { width: 390, height: 844 }], ["small phone, 320 px", { width: 320, height: 568 }]] as const) {
  test(`every page loads cleanly (${label})`, async ({ page, request }) => {
    const [id] = await addBooks(request, "lighthouse.epub");
    expect((await request.post("/api/shelves", { data: { name: "Sea Books", bookIds: [id] } })).status()).toBe(201);
    await page.setViewportSize(size);
    const errors = watchErrors(page);
    for (const [p, ready] of [...PAGES, [`/books/${id}`, heading("The Lighthouse Keeper")] as const]) {
      await page.goto(p);
      await expect(ready(page), `${p} shows its content`).toBeVisible();
      await expect(loaders(page), `${p} has nothing left loading`).toHaveCount(0);
      await page.waitForLoadState("networkidle").catch(() => {}); // the event stream never idles; best effort
      // Home's tiles slide to their places: measure when they stand still.
      await expect.poll(() => page.evaluate(() => document.getAnimations().filter((a) => !(a instanceof CSSAnimation)).length), `${p} stands still`).toBe(0);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow, `${p} scrolls sideways at ${size.width} px`).toBeLessThanOrEqual(0);
    }
    errors.expectNone();
  });
}
