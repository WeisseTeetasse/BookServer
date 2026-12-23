// The number in the middle of the pace ring: big enough to read and inside the
// ring, at every widget width and screen that shows it.
import { expect, type Page } from "@playwright/test";
import { test } from "./helpers";

const stats = (progress: number) => ({
  today: "2026-12-23",
  days: [],
  pagesPerDay: 30,
  booksPerMonth: [],
  year: 2026,
  yearBooks: progress,
  yearPages: 0,
  yearMinutes: 0,
  minutesPerDay: 0,
  minutesPerMonth: [],
  finishTime: { books: 0, buckets: [] },
  topAuthors: [],
  ratingCount: 0,
  koboMinutes: 0,
  pace: {
    id: 1, metric: "book", goal: progress + 2, progress, startDate: "2026-01-01", endDate: "2027-01-01",
    description: "", state: "active", archived: false, expected: progress + 1, ahead: -1, daysLeft: 9,
  },
});

/** Only this page sees the figures and the layout: nothing is stored. */
async function fake(page: Page, progress: number, w: number) {
  const items = [{ id: "s", type: "stats", w, h: 4, opts: {} }];
  await page.route("**/api/home/stats*", (r) => r.fulfill({ json: stats(progress) }));
  await page.route("**/api/prefs/web.home.layout", (r) =>
    r.fulfill({ json: { key: "web.home.layout", updatedAt: "2026-12-22T00:00:00Z", value: { version: 3, items } } }),
  );
}

for (const progress of [7, 38, 388]) {
  test(`the pace ring shows ${progress} readably`, async ({ page }) => {
    for (const [width, w] of [[1440, 4], [1440, 8], [1440, 12], [1000, 4], [768, 8], [390, 8], [320, 8]]) {
      await page.setViewportSize({ width, height: 900 });
      await page.unrouteAll();
      await fake(page, progress, w);
      await page.goto("/");
      const num = page.locator(".st-ring .st-ring-num");
      await expect(num).toHaveText(String(progress));
      const m = await num.evaluate((el: SVGTextElement) => ({
        units: el.getBBox().width,
        // The size really in use: a style from elsewhere once overrode the drawing's own.
        px: parseFloat(getComputedStyle(el).fontSize) * (el.ownerSVGElement!.getBoundingClientRect().width / 100),
      }));
      const at = `${progress} at ${width} px, width ${w}`;
      // The hole is 71 of the drawing's 100 units across; leave air on both sides.
      expect(m.units, `${at}: inside the ring`).toBeLessThanOrEqual(60);
      expect(m.px, `${at}: letter size`).toBeGreaterThanOrEqual(15); // three digits on the narrowest phone
      if (process.env.RING_SHOTS) {
        await page.locator('[data-stat="pace"]').screenshot({ path: `${process.env.RING_SHOTS}/${progress}-${width}-${w}.png` });
        console.log(at, JSON.stringify(m));
      }
    }
  });
}
