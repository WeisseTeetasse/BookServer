// A suspected duplicate goes through the whole path: upload, review queue,
// decision in the browser, and the result on the server.
import { expect } from "@playwright/test";
import { addBooks, epub, getBook, importedIds, test, uploadJob, watchErrors } from "./helpers";

test("a duplicate upload is reviewed and both books are kept", async ({ page, request }) => {
  const errors = watchErrors(page);
  const [old] = await addBooks(request, "lighthouse.epub");
  await page.goto("/library");
  const input = page.locator('input[type="file"][accept*="epub"]').first();
  const job = await uploadJob(page, () => input.setInputFiles([epub("lighthouse-again.epub")]));
  const [again] = await importedIds(request, job, ["lighthouse-again.epub"]);
  await page.goto("/review");
  await expect(page.getByText("Is this the same book?")).toBeVisible();
  await expect(page.getByText("Both have the same ISBN.")).toBeVisible();
  await page.getByRole("button", { name: /Keep both/ }).click();
  await expect(page.getByRole("heading", { name: "All caught up" })).toBeVisible();
  await expect
    .poll(async () => (await (await request.get("/api/review")).json()).total)
    .toBe(0);
  for (const id of [old, again]) expect((await getBook(request, id)).title).toBe("The Lighthouse Keeper");
  errors.expectNone();
});

test("a book finished on a Kobo asks for stars and a review", async ({ page, request }) => {
  const errors = watchErrors(page);
  // A pretend Kobo reports the book as finished.
  const [id] = await addBooks(request, "lighthouse.epub");
  const { uuid } = await getBook(request, id);
  const dev = await (await request.post("/api/kobo/devices", { data: { name: "Test Kobo" } })).json();
  const base = new URL(dev.apiEndpoints[0]).pathname;
  await page.goto("/");
  const badge = page.getByTitle("1 waiting for your decision");
  await expect(badge).toHaveCount(0);
  const at = new Date().toISOString();
  const put = await request.put(`${base}/v1/library/${uuid}/state`, {
    data: { ReadingStates: [{ EntitlementId: uuid, LastModified: at, StatusInfo: { Status: "Finished", LastModified: at, TimesStartedReading: 1 } }] },
  });
  expect(put.ok()).toBeTruthy();

  // The count appears in the top bar by itself and leads to the form.
  await badge.click();
  await expect(page.getByText("How was it?")).toBeVisible();
  const ok = page.getByRole("button", { name: /^OK/ });
  await expect(ok).toBeDisabled();
  await page.getByRole("button", { name: "4.5 stars" }).click();
  await page.getByRole("textbox", { name: /Your review/ }).fill("Salt, fog and a light that stays on.");
  if (process.env.E2E_SHOTS) await page.screenshot({ path: `${process.env.E2E_SHOTS}/rate-${page.viewportSize()!.width}.png` });
  await ok.click();
  await expect(page.getByRole("heading", { name: "All caught up" })).toBeVisible();

  await page.goto(`/books/${id}`);
  await expect(page.getByText("Your rating · 4.5")).toBeVisible();
  await expect(page.getByText("Salt, fog and a light that stays on.")).toBeVisible();
  errors.expectNone();
});
