// The other books being read, beside the featured one on the home page. On a
// narrow screen they get a row of their own, however few or many they are.
import { expect, type Locator } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

const box = async (l: Locator) => (await l.boundingBox())!;
const BOOKS = ["lighthouse.epub", "harbour.epub", "orchard.epub", "live.epub", "drop-north.epub", "drop-south.epub"];

// One other book makes a box small enough to squeeze in beside the text; five fill a row.
for (const others of [1, 5]) {
  test(`Also reading with ${others} other: on screen at every width, and picks the featured book`, async ({ page, request }) => {
    const ids = await addBooks(request, ...BOOKS.slice(0, others + 1));
    for (const id of ids) {
      expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "reading" } })).ok()).toBeTruthy();
    }
    // Preferences outlive a test's books: forget which one an earlier test put first.
    expect((await request.put("/api/prefs/web.home.featured", { data: { value: 0 } })).ok()).toBeTruthy();
    const errors = watchErrors(page);
    await page.goto("/");
    const also = page.locator(".hero-also");
    for (const width of [320, 390, 430, 768, 900, 1440]) {
      await page.setViewportSize({ width, height: 844 });
      await expect(also.getByText("Also reading"), `${width} px`).toBeVisible();
      const vista = await box(page.locator(".vista"));
      const row = await box(also);
      const cover = await box(page.locator(".hero-cover"));
      const text = await box(page.locator(".hero-text"));
      expect(row.x, `${width} px`).toBeGreaterThanOrEqual(0);
      expect(row.x + row.width, `${width} px: inside the screen`).toBeLessThanOrEqual(width);
      expect(row.y + row.height, `${width} px: inside the landscape`).toBeLessThanOrEqual(vista.y + vista.height);
      expect(text.x, `${width} px: text beside the cover`).toBeGreaterThanOrEqual(cover.x + cover.width - 1);
      if (width <= 900) {
        expect(row.y, `${width} px: below the text`).toBeGreaterThanOrEqual(text.y + text.height);
        expect(row.y, `${width} px: below the cover`).toBeGreaterThanOrEqual(cover.y + cover.height);
        expect(text.x + text.width, `${width} px: the text gets the rest of the line`).toBeGreaterThan(width - 45);
      }
      for (const b of await also.getByRole("button").all()) expect((await box(b)).width).toBeGreaterThan(20);
    }

    await page.setViewportSize({ width: 390, height: 844 });
    const before = await page.locator(".hero-text h1").textContent();
    await also.getByRole("button").first().click();
    await expect(page.locator(".hero-text h1")).not.toHaveText(before!);
    errors.expectNone();
  });
}
