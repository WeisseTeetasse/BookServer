// The top of the home page on narrow screens: the cover, the text right beside
// it, and the other books being read in a row of their own underneath.
//
// iOS Safari sized the cover's column from the image file (975 px wide), not
// from the small box on screen, and pushed the text off the screen. The WebKit
// used here does not do that by itself, so a second run makes the image ask for
// its file's size wherever the layout lets it.
import { expect, type Locator, type Page } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

const box = async (l: Locator) => (await l.boundingBox())!;
const BOOKS = ["lighthouse.epub", "harbour.epub", "orchard.epub", "live.epub", "drop-north.epub", "drop-south.epub"];
const LONG = "The Extraordinarily Incomprehensible Chronicles of a Lighthousekeeper's Granddaughter";
const BIG_COVER = '<svg xmlns="http://www.w3.org/2000/svg" width="975" height="1500"><rect width="975" height="1500" fill="#357"/></svg>';

/** Big cover files, and a long title for the first book. */
async function bigCoversAndLongTitle(page: Page, longId: number) {
  await page.route("**/api/books/*/cover*", (r) => r.fulfill({ contentType: "image/svg+xml", body: BIG_COVER }));
  await page.route("**/api/books?*status=reading*", async (r) => {
    const res = await r.fetch();
    const json = await res.json();
    for (const b of json.items) {
      if (b.id === longId) b.title = LONG;
      b.coverUrl ??= `/api/books/${b.id}/cover?v=1`;
    }
    await r.fulfill({ response: res, json });
  });
}

async function check(page: Page, width: number, what: string) {
  const at = `${width} px, ${what}`;
  const vista = await box(page.locator(".vista"));
  const cover = await box(page.locator(".hero-cover"));
  const text = await box(page.locator(".hero-text"));
  expect(text.x - (cover.x + cover.width), `${at}: text starts right after the cover`).toBeLessThanOrEqual(50);
  expect(text.x - (cover.x + cover.width), `${at}: text beside the cover`).toBeGreaterThanOrEqual(-1);
  for (const part of [".hero-text", ".hero-text h1", ".hero-act > *", ".hero-text .kick", ".hero-text .by"]) {
    const b = await box(page.locator(part).first());
    expect(b.x + b.width, `${at}: ${part} on screen`).toBeLessThanOrEqual(width);
  }
  const h1 = page.locator(".hero-text h1");
  expect(await h1.evaluate((e) => e.scrollWidth - e.clientWidth), `${at}: title not cut off`).toBeLessThanOrEqual(1);
  const also = page.locator(".hero-also");
  if ((await also.count()) === 0) return;
  const row = await box(also);
  expect(row.x + row.width, `${at}: row on screen`).toBeLessThanOrEqual(width);
  expect(row.y, `${at}: row below the text`).toBeGreaterThanOrEqual(text.y + text.height);
  expect(row.y, `${at}: row below the cover`).toBeGreaterThanOrEqual(cover.y + cover.height);
  expect(row.y + row.height, `${at}: row inside the landscape`).toBeLessThanOrEqual(vista.y + vista.height);
  for (const b of await also.getByRole("button").all()) expect((await box(b)).width, at).toBeGreaterThan(20);
}

for (const others of [0, 1, 5]) {
  for (const ratio of ["", "when the image asks for its file size"]) {
    test(`the home banner with ${others} other books ${ratio}`, async ({ page, request }) => {
      const ids = await addBooks(request, ...BOOKS.slice(0, others + 1));
      for (const id of ids) {
        expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "reading" } })).ok()).toBeTruthy();
      }
      // Preferences outlive a test's books: forget which one an earlier test put first.
      expect((await request.put("/api/prefs/web.home.featured", { data: { value: 0 } })).ok()).toBeTruthy();
      await bigCoversAndLongTitle(page, ids[0]);
      const errors = watchErrors(page);
      await page.goto("/");
      await expect(page.locator(".hero-cover img")).toBeVisible();
      if (ratio) await page.addStyleTag({ content: ".hero-cover { aspect-ratio: auto !important; } .hero-cover img { height: auto !important; }" });

      for (const width of [320, 390, 396, 430, 768, 820, 900]) {
        await page.setViewportSize({ width, height: 844 });
        await expect(page.locator(".hero-also")).toHaveCount(others ? 1 : 0);
        // Tap through the others, so that long and short titles both come first.
        for (let tap = 0; tap <= Math.min(others, 1); tap++) {
          const title = await page.locator(".hero-text h1").textContent();
          await check(page, width, title!);
          if (!others) break;
          await page.locator(".hero-also button").first().click();
          await expect(page.locator(".hero-text h1")).not.toHaveText(title!);
        }
      }
      // Wide screens (iPad on its side, desktop): the cover keeps its shape and the text follows it.
      for (const width of [1180, 1440]) {
        await page.setViewportSize({ width, height: 844 });
        const cover = await box(page.locator(".hero-cover"));
        const text = await box(page.locator(".hero-text"));
        expect(cover.width, `${width} px: cover width`).toBeLessThanOrEqual(240);
        expect(text.x - (cover.x + cover.width), `${width} px: text after the cover`).toBeLessThanOrEqual(60);
      }
      errors.expectNone();
    });
  }
}
