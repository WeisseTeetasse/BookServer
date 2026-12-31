// "Looking back" on a Read book's page, at every width: the card and a day's
// tip stay inside the page, and on a phone a tap shows the day.
import { expect, type Page } from "@playwright/test";
import { addBooks, test } from "./helpers";

const DAYS = 25;
const day = (i: number) => `2026-09-${String(i + 1).padStart(2, "0")}`;
const days = Array.from({ length: DAYS }, (_, i) => ({ day: day(i), pages: 20 + i, minutes: 60 + i * 5 }));

/** Only this page sees the figures: nothing is stored. */
async function open(page: Page, id: number, quotes: number) {
  await page.route(`**/api/books/${id}`, async (r) => r.fulfill({ json: { ...(await (await r.fetch()).json()), status: "read" } }));
  await page.route(`**/api/books/${id}/stats`, (r) =>
    r.fulfill({
      json: {
        status: "read", highlights: quotes, startedAt: day(0), finishedAt: day(DAYS - 1), days: DAYS, minutesSpent: 3000, accent: "#885900",
        lookBack: { timed: true, days, longestDay: days[DAYS - 1], fastestDay: days[3], pagesPerHour: 100, longestRun: { days: DAYS, from: day(0), to: day(DAYS - 1) }, speed: { pagesPer: "hour", speed: 48, usual: 121, percent: -160 } },
      },
    }),
  );
  await page.route("**/api/highlights?*", (r) =>
    r.fulfill({
      json: {
        total: quotes,
        items: Array.from({ length: quotes }, (_, i) => ({ id: i + 1, kind: "highlight", bookId: id, text: "Some words worth keeping. ".repeat(4 + i * 8), createdAt: "2026-09-10T18:00:00Z" })),
      },
    }),
  );
  await page.goto(`/books/${id}`);
  await expect(page.locator(".lb-box")).toBeVisible();
}

const inside = (page: Page) =>
  page.evaluate(() => {
    const box = document.querySelector(".lb-box")!.getBoundingClientRect();
    const out = [...document.querySelectorAll(".lb-tip, .lb-fig b, .lb-fig em, .lb-stack .on blockquote, .lb-bars")]
      .filter((el) => {
        const r = document.createRange();
        r.selectNodeContents(el);
        const c = r.getBoundingClientRect();
        return c.left < box.left || c.right > box.right || c.top < box.top || c.bottom > box.bottom + 1;
      })
      .map((el) => el.className || el.textContent);
    return { out, sideways: document.documentElement.scrollWidth - document.documentElement.clientWidth };
  });

test("the card and every day's tip fit at every width", async ({ page, request }) => {
  const [id] = await addBooks(request, "lighthouse.epub");
  for (const quotes of [0, 2]) {
    await page.unrouteAll();
    await open(page, id, quotes);
    for (const width of [1920, 1440, 1000, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      for (const i of [0, 12, DAYS - 1]) {
        await page.locator(`.lb-bars [data-i="${i}"]`).hover();
        await expect(page.locator(".lb-tip b")).toContainText(`${i + 1} Sep`);
        expect(await inside(page), `${width} px, ${quotes} highlights, day ${i}`).toEqual({ out: [], sideways: 0 });
      }
    }
  }
});

test.describe("on a phone", () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });
  test("a tap shows the day until another place is tapped", async ({ page, request }) => {
    const [id] = await addBooks(request, "lighthouse.epub");
    await open(page, id, 0);
    await page.locator('.lb-bars [data-i="4"]').tap();
    await expect(page.locator(".lb-tip")).toContainText("1 h 20 · 24 pages");
    await page.locator('.lb-bars [data-i="5"]').tap();
    await expect(page.locator(".lb-tip")).toContainText("1 h 25 · 25 pages");
    await page.locator(".bp-desc, .bp-lbl").first().tap();
    await expect(page.locator(".lb-tip")).toHaveCount(0);
  });
});
