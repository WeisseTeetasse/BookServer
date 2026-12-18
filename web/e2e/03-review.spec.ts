// A suspected duplicate goes through the whole path: upload, review queue,
// decision in the browser, and the result on the server.
import { expect, test } from "@playwright/test";
import { epub, jobsIdle, watchErrors } from "./helpers";

test("a duplicate upload is reviewed and both books are kept", async ({ page, request }) => {
  const errors = watchErrors(page);
  await page.goto("/library");
  await page.locator('input[type="file"][accept*="epub"]').first().setInputFiles([epub("lighthouse-again.epub")]);
  await jobsIdle(request);
  await page.goto("/review");
  await expect(page.getByText("Is this the same book?")).toBeVisible();
  await expect(page.getByText("Both have the same ISBN.")).toBeVisible();
  await page.getByRole("button", { name: /Keep both/ }).click();
  await expect(page.getByRole("heading", { name: "All caught up" })).toBeVisible();
  await expect
    .poll(async () => (await (await request.get("/api/review")).json()).total)
    .toBe(0);
  const books = await (await request.get("/api/books?q=Lighthouse")).json();
  expect(books.items.filter((b: { title: string }) => b.title === "The Lighthouse Keeper")).toHaveLength(2);
  errors.expectNone();
});
