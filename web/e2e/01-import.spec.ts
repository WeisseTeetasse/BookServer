// Uploading books in the browser: the files go to the real server, are
// imported in the background, and show up in the library without a reload.
import { expect } from "@playwright/test";
import { asOnHomeNetwork, epub, expectKepubs, importedIds, test, uploadJob, watchErrors } from "./helpers";

test("books added with Add books appear in the library", async ({ page, request }) => {
  const errors = watchErrors(page);
  await asOnHomeNetwork(page);
  await page.goto("/library");
  await expect(page.getByText("No books yet")).toBeVisible();
  const files = ["lighthouse.epub", "harbour.epub", "orchard.epub"];
  const input = page.locator('input[type="file"][accept*="epub"]').first();
  const job = await uploadJob(page, () => input.setInputFiles(files.map(epub)));
  for (const title of ["The Lighthouse Keeper", "Harbour Lights", "The Orchard Year"]) {
    await expect(page.getByText(title, { exact: true }).first()).toBeVisible({ timeout: 20_000 });
  }
  // Each file became a book of its own, and each gets its KEPUB for the Kobo.
  await expectKepubs(request, await importedIds(request, job, files));
  errors.expectNone();
});
