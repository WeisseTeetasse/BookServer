// The top-bar search in WebKit: ⌘K, results by name, the panel stays inside
// the window (it ran off the right edge in Safari, commit a194c40), and
// search inside the books finds words from the text.
import { expect, test } from "@playwright/test";
import { jobsIdle, watchErrors } from "./helpers";

test("⌘K finds a book by name and opens it", async ({ page }) => {
  const errors = watchErrors(page);
  await page.goto("/");
  await page.keyboard.press("Meta+k");
  const field = page.getByRole("combobox", { name: "Search everything" });
  await expect(field).toBeFocused();
  await field.fill("orchard");
  const panel = page.getByRole("listbox");
  await expect(panel.getByText("The Orchard Year").first()).toBeVisible();
  await field.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "The Orchard Year" })).toBeVisible();
  errors.expectNone();
});

for (const width of [1440, 1100, 900]) {
  test(`the results panel stays inside a ${width} px window`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/library");
    // Narrow windows show only a search button in the top bar; ⌘K opens the field everywhere.
    await page.keyboard.press("Meta+k");
    await page.getByRole("combobox", { name: "Search everything" }).fill("light");
    const panel = page.getByRole("listbox");
    await expect(panel.getByText("Harbour Lights").first()).toBeVisible();
    const box = (await panel.boundingBox())!;
    const inner = await page.evaluate(() => document.documentElement.clientWidth);
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(inner);
  });
}

test("search inside the books finds words from the text", async ({ page, request }) => {
  await jobsIdle(request); // the text index is built in the background
  await page.goto("/");
  const field = page.getByRole("combobox", { name: "Search everything" });
  await field.fill("in:ferry");
  await expect(page.getByRole("listbox").getByText("Harbour Lights").first()).toBeVisible({ timeout: 20_000 });
});
