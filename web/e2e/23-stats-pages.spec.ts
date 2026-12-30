// The Stats pages in a real browser: what only a layout engine can tell, and
// the Listened switch against the real server.
import { expect } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

test("covers of several books finished on the best day stay inside the month's panel", async ({ page, request }) => {
  for (const id of await addBooks(request, "lighthouse.epub", "harbour.epub", "orchard.epub")) {
    expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "read" } })).ok()).toBeTruthy();
  }
  // The best day of the month: its bar is as tall as bars get.
  await page.route("**/api/stats/year*", async (route) => {
    const res = await route.fetch();
    const y = await res.json();
    y.days.find((d: { day: string }) => d.day === y.today).pages = 200;
    await route.fulfill({ response: res, json: y });
  });
  const errors = watchErrors(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/stats/year");
  const panel = page.locator(".sx-open");
  await expect(panel.locator(".sx-days .sx-bk")).toHaveCount(3);
  const outer = (await panel.boundingBox())!;
  for (const part of [panel.locator(".sx-days .sx-bk").first(), panel.locator(".sx-days span").last()]) {
    const r = (await part.boundingBox())!;
    expect(r.y).toBeGreaterThanOrEqual(outer.y);
    expect(r.y + r.height).toBeLessThanOrEqual(outer.y + outer.height);
  }
  errors.expectNone();
});

test("a book marked as listened to stays so, on its page as well", async ({ page, request }) => {
  const [id] = await addBooks(request, "lighthouse.epub");
  expect((await request.patch(`/api/books/${id}/reading`, { data: { status: "read" } })).ok()).toBeTruthy();
  await page.goto("/stats");
  const toggle = page.getByRole("button", { name: "Listened to The Lighthouse Keeper" });
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await expect(toggle).toBeEnabled();
  await page.goto(`/books/${id}`);
  await expect(page.getByRole("button", { name: "Listened", exact: true })).toHaveAttribute("aria-pressed", "true");
});

test("a window left open over an update opens Stats with the new app", async ({ page }) => {
  await page.goto("/library");
  await expect(page.getByRole("heading", { level: 1, name: "Library" })).toBeVisible();
  // What the update did: the part this window knows by name is gone.
  let asked = 0;
  await page.route("**/assets/StatsRoutes-*.js", async (route) => {
    if (asked++ === 0) await route.fulfill({ status: 404, body: "not found" });
    else await route.continue();
  });
  await page.getByRole("link", { name: "Stats" }).click();
  await expect(page.getByRole("heading", { name: "0 books finished", level: 2 })).toBeVisible();
  await expect(page).toHaveURL(/\/stats$/);
  expect(asked).toBeGreaterThan(1);
});
