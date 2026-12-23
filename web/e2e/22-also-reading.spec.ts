// The other books being read, beside the featured one on the home page: they
// are shown on a phone too, not only on wide screens.
import { expect, type Locator } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

const box = async (l: Locator) => (await l.boundingBox())!;

test("Also reading is on screen at every width, and picks the featured book", async ({ page, request }) => {
  const ids = await addBooks(request, "lighthouse.epub", "harbour.epub", "orchard.epub", "live.epub", "drop-north.epub", "drop-south.epub");
  for (const id of ids) {
    expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "reading" } })).ok()).toBeTruthy();
  }
  const errors = watchErrors(page);
  await page.goto("/");
  const also = page.locator(".hero-also");
  for (const width of [320, 390, 768, 900, 1440]) {
    await page.setViewportSize({ width, height: 844 });
    await expect(also.getByText("Also reading"), `${width} px`).toBeVisible();
    const vista = await box(page.locator(".vista"));
    const row = await box(also);
    const cover = await box(page.locator(".hero-cover"));
    const title = await box(page.locator(".hero-text h1"));
    expect(row.x, `${width} px`).toBeGreaterThanOrEqual(0);
    expect(row.x + row.width, `${width} px: inside the screen`).toBeLessThanOrEqual(width);
    expect(row.y + row.height, `${width} px: inside the landscape`).toBeLessThanOrEqual(vista.y + vista.height);
    expect(title.x, `${width} px: title beside the cover`).toBeGreaterThanOrEqual(cover.x + cover.width - 1);
    for (const b of await also.getByRole("button").all()) expect((await box(b)).width).toBeGreaterThan(20);
  }

  await page.setViewportSize({ width: 390, height: 844 });
  const before = await page.locator(".hero-text h1").textContent();
  await also.getByRole("button").first().click();
  await expect(page.locator(".hero-text h1")).not.toHaveText(before!);
  errors.expectNone();
});
