// Live updates: a change made elsewhere (another tab, another UI, the Kobo)
// reaches an open page through the event stream, without a reload.
import { expect, test } from "@playwright/test";
import { bookId } from "./helpers";

test("a status changed through the API shows up on an open book page", async ({ page, request }) => {
  const id = await bookId(request, "Harbour Lights");
  await page.goto(`/books/${id}`);
  const status = page.getByRole("radiogroup", { name: "Reading status" });
  await expect(status).toBeVisible();
  const res = await request.patch(`/api/books/${id}/reading`, { data: { status: "dnf" } });
  expect(res.ok()).toBeTruthy();
  await expect(status.getByRole("radio", { name: "DNF" })).toHaveAttribute("aria-checked", "true");
});

test("a book uploaded elsewhere appears in an open library", async ({ page, request }) => {
  await page.goto("/library");
  await expect(page.getByText("Harbour Lights", { exact: true }).first()).toBeVisible();
  const before = (await (await request.get("/api/books")).json()).total;
  // Upload through the API, as another UI would.
  const res = await request.post("/api/uploads", {
    multipart: { files: { name: "live.epub", mimeType: "application/epub+zip", buffer: await liveBook() } },
  });
  expect(res.status()).toBe(202);
  await expect(page.getByText("Live Arrival", { exact: true }).first()).toBeVisible({ timeout: 20_000 });
  expect((await (await request.get("/api/books")).json()).total).toBe(before + 1);
});

// An EPUB that only this test uploads: a renamed copy of a fixture would be
// an identical file (skipped), so the fixture folder has its own.
async function liveBook() {
  const fs = await import("node:fs/promises");
  const { epub } = await import("./helpers");
  return fs.readFile(epub("live.epub"));
}
