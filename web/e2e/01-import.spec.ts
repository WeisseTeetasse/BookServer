// Uploading books in the browser: the files go to the real server, are
// imported in the background, and show up in the library without a reload.
import { expect, test } from "@playwright/test";
import { asOnHomeNetwork, epub, watchErrors } from "./helpers";

test("books added with Add books appear in the library", async ({ page }) => {
  const errors = watchErrors(page);
  await asOnHomeNetwork(page);
  await page.goto("/library");
  await expect(page.getByText("No books yet")).toBeVisible();
  await page.locator('input[type="file"][accept*="epub"]').first().setInputFiles([
    epub("lighthouse.epub"),
    epub("harbour.epub"),
    epub("orchard.epub"),
  ]);
  for (const title of ["The Lighthouse Keeper", "Harbour Lights", "The Orchard Year"]) {
    await expect(page.getByText(title, { exact: true }).first()).toBeVisible({ timeout: 20_000 });
  }
  errors.expectNone();
});
