// Live updates: a change made elsewhere (another tab, another UI, the Kobo)
// reaches an open page through the event stream, without a reload.
import { expect } from "@playwright/test";
import { addBooks, test } from "./helpers";

test("a status changed through the API shows up on an open book page", async ({ page, request }) => {
  const [id] = await addBooks(request, "harbour.epub");
  await page.goto(`/books/${id}`);
  const banner = page.locator(".bp-ban");
  await expect(page.getByRole("heading", { level: 1, name: "Harbour Lights" })).toBeVisible();
  const res = await request.patch(`/api/books/${id}/reading`, { data: { status: "dnf" } });
  expect(res.ok()).toBeTruthy();
  await expect(banner.getByRole("button", { name: "DNF" })).toBeVisible();
});

test("a book uploaded elsewhere appears in an open library", async ({ page, request }) => {
  await addBooks(request, "harbour.epub");
  await page.goto("/library");
  await expect(page.getByText("Harbour Lights", { exact: true }).first()).toBeVisible();
  await addBooks(request, "live.epub");
  await expect(page.getByText("Live Arrival", { exact: true }).first()).toBeVisible({ timeout: 20_000 });
});
