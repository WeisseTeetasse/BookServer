// Phones: what has to be on screen at 390 px, and the widgets that used to cut their content off.
import { expect, type Locator } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

const PHONE = { width: 390, height: 844 };
const box = async (l: Locator) => (await l.boundingBox())!;

test("the top bar keeps every section, search and Arrange inside the screen", async ({ page }) => {
  await page.setViewportSize(PHONE);
  await page.goto("/");
  const bar = page.locator(".topbar");
  const items = [
    ...["Home", "Library", "Highlights", "Settings"].map((name) => bar.getByRole("link", { name, exact: true })),
    bar.locator(".sbox-field"),
    bar.getByRole("button", { name: "Arrange" }),
  ];
  let right = 0;
  for (const item of items) {
    await expect(item).toBeVisible();
    const b = await box(item);
    expect(b.x, "items don't overlap").toBeGreaterThanOrEqual(right);
    right = b.x + b.width;
  }
  expect(right).toBeLessThanOrEqual(PHONE.width);
});

test("Stats shows all six figures, each whole inside the widget", async ({ page }) => {
  for (const width of [390, 768]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const widget = page.locator(".w-stats");
    const tiles = widget.locator(".st-tile");
    await expect(tiles).toHaveCount(6);
    const w = await box(widget);
    for (const tile of await tiles.all()) {
      await expect(tile, `${width} px`).toBeVisible();
      const t = await box(tile);
      expect(t.y + t.height, `${width} px: inside the widget`).toBeLessThanOrEqual(w.y + w.height);
      expect(t.height, `${width} px: room for its chart`).toBeGreaterThan(110);
    }
  }
});

test("a small Now reading keeps room for its text in a 1000 px window", async ({ page, request }) => {
  const [id] = await addBooks(request, "lighthouse.epub");
  expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "reading" } })).ok()).toBeTruthy();
  const items = ["nowreading", "goals", "streak"].map((type) => ({ id: type, type, w: 4, h: 4, opts: {} }));
  // Only this page sees the layout: it is not stored, so other tests keep the default one.
  await page.route("**/api/prefs/web.home.layout", (r) =>
    r.fulfill({ json: { key: "web.home.layout", updatedAt: "2026-12-22T00:00:00Z", value: { version: 3, items } } }),
  );
  await page.setViewportSize({ width: 1000, height: 800 });
  await page.goto("/");
  const card = page.locator(".nr-card");
  await expect(card).toHaveCount(1);
  expect((await box(card.locator(".nr-t"))).width).toBeGreaterThan((await box(card)).width / 2);
});

test("the book page puts the title beside the cover and the rest below it", async ({ page, request }) => {
  const [id] = await addBooks(request, "lighthouse.epub");
  const errors = watchErrors(page);
  await page.setViewportSize(PHONE);
  await page.goto(`/books/${id}`);
  const cover = await box(page.locator(".bp-cover"));
  const title = await box(page.getByRole("heading", { level: 1 }));
  const status = await box(page.locator(".bp-acts .bp-pill").first());
  const about = await box(page.locator(".bp-under"));
  expect(title.x).toBeGreaterThanOrEqual(cover.x + cover.width);
  expect(title.x + title.width).toBeLessThanOrEqual(PHONE.width);
  expect(status.y).toBeGreaterThanOrEqual(cover.y + cover.height);
  expect(about.width).toBeGreaterThan(PHONE.width * 0.9);
  errors.expectNone();
});
