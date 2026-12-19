// Copy buttons work as on the home network (plain http, no clipboard API):
// the browser copies the text and the button says so.
import { expect } from "@playwright/test";
import { asOnHomeNetwork, test, watchErrors } from "./helpers";

test("a log line is copied over plain http", async ({ page }) => {
  const errors = watchErrors(page);
  await asOnHomeNetwork(page);
  await page.goto("/settings/activity");
  // What was copied: execCommand("copy") fires a copy event with the selection.
  await page.evaluate(() => {
    document.addEventListener("copy", () => ((window as unknown as { copied: string }).copied = String(getSelection() ?? "")));
  });
  await page.locator(".log-main").first().click();
  await page.getByRole("button", { name: "Copy this line" }).click();
  await expect(page.getByRole("button", { name: "Copied" })).toBeVisible();
  const copied = await page.evaluate(() => (window as unknown as { copied?: string }).copied ?? "");
  expect(copied.length).toBeGreaterThan(0);
  errors.expectNone();
});
