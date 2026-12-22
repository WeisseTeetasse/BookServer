// Picked books across shelves, searches and filters; the search fields that
// follow the address; commands from the search on the page they belong to.
import { expect, type APIRequestContext, type Page } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

/** Runs the first row of the global search (⌘K), by keyboard: rows still move while results arrive. */
async function command(page: Page, text: string, option: string | RegExp) {
  await page.keyboard.press("Meta+k");
  await page.getByRole("combobox", { name: "Search everything" }).fill(text);
  await expect(page.getByRole("option").first()).toContainText(option);
  await page.keyboard.press("Enter");
}

async function shelf(request: APIRequestContext, name: string, ...bookIds: number[]): Promise<number> {
  const res = await request.post("/api/shelves", { data: { name, kind: "manual", bookIds } });
  expect(res.ok()).toBeTruthy();
  return ((await res.json()) as { id: number }).id;
}

const pick = async (page: Page, title: RegExp) => {
  await page.getByRole("button", { name: "Select", exact: true }).click();
  await page.getByTitle(title).first().click();
  await expect(page.getByText("1 selected")).toBeVisible();
};

/** Opens the Delete window, checks which books it names, and cancels. */
async function deleteNames(page: Page, title: string) {
  await page.getByRole("toolbar", { name: "Selected books" }).getByRole("button", { name: "Delete" }).click();
  const named = page.getByRole("alertdialog").getByRole("list", { name: "Books to delete" }).getByRole("listitem");
  await expect(named).toHaveCount(1);
  await expect(named).toContainText(title);
  await page.getByRole("alertdialog").getByRole("button", { name: "Cancel" }).click();
}

test("picked books are left behind when another shelf opens", async ({ page, request }) => {
  const errors = watchErrors(page);
  const [a, b] = await addBooks(request, "harbour.epub", "lighthouse.epub");
  const from = await shelf(request, "Aaa", a);
  const to = await shelf(request, "Bbb", b);
  await page.goto(`/shelves/${from}`);
  await pick(page, /^Harbour Lights/);
  await command(page, "Bbb", "Bbb");
  await expect(page).toHaveURL(new RegExp(`/shelves/${to}$`));
  await expect(page.getByRole("heading", { level: 1, name: "Bbb" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Select", exact: true })).toBeVisible();
  await expect(page.getByRole("toolbar", { name: "Selected books" })).toHaveCount(0);
  errors.expectNone();
});

test("picked books survive a search, and Delete names them even when hidden", async ({ page, request }) => {
  await addBooks(request, "harbour.epub", "lighthouse.epub");
  await page.goto("/library");
  await pick(page, /^Harbour Lights/);
  await page.getByRole("searchbox", { name: "Search the library" }).fill("lighthouse");
  await expect(page.getByTitle(/^Harbour Lights/)).toHaveCount(0);
  await expect(page.getByText("1 selected")).toBeVisible();
  await deleteNames(page, "Harbour Lights");
});

test("Delete shows what sets two copies of the same book apart", async ({ page, request }) => {
  const errors = watchErrors(page);
  await addBooks(request, "lighthouse.epub", "lighthouse-again.epub");
  await page.goto("/library");
  await page.getByRole("button", { name: "Select", exact: true }).click();
  for (const n of [0, 1]) await page.getByTitle(/^The Lighthouse Keeper/).nth(n).click();
  await expect(page.getByText("2 selected")).toBeVisible();
  await page.getByRole("toolbar", { name: "Selected books" }).getByRole("button", { name: "Delete" }).click();
  const named = page.getByRole("alertdialog").getByRole("list", { name: "Books to delete" }).getByRole("listitem");
  await expect(named).toHaveCount(2);
  const [first, second] = await named.allTextContents();
  expect(first).not.toBe(second);
  await expect(named.filter({ hasText: "Coast Stories, book 1" })).toHaveCount(1);
  if (process.env.E2E_SHOT) await page.screenshot({ path: process.env.E2E_SHOT });
  await page.getByRole("alertdialog").getByRole("button", { name: "Cancel" }).click();
  errors.expectNone();
});

test("the library search keeps every letter at any typing speed", async ({ page, request }) => {
  await addBooks(request, "harbour.epub");
  await page.goto("/library");
  const field = page.getByRole("searchbox", { name: "Search the library" });
  for (const delay of [150, 145, 155]) {
    await field.fill("");
    await field.click();
    await page.keyboard.type("harbour lights", { delay });
    await expect(page).toHaveURL(/q=harbour\+lights$/);
    await expect(field).toHaveValue("harbour lights");
  }
});

test("New shelf from the search opens on the Shelves page, again and again, and not on Back or reload", async ({ page }) => {
  const dialog = page.getByRole("dialog", { name: "New shelf" });
  await page.goto("/highlights");
  await command(page, "shelves", "Shelves");
  await expect(page).toHaveURL(/\/library\/shelves$/);
  for (let i = 0; i < 2; i++) {
    await command(page, "new shelf", "New shelf");
    await expect(dialog).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  }
  await command(page, "new shelf", "New shelf");
  await page.getByRole("textbox", { name: "Name" }).fill("P6");
  await page.getByRole("button", { name: "Create shelf" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "P6" })).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(/\/library\/shelves$/);
  await expect(page.getByText("1 shelf", { exact: true })).toBeVisible();
  await expect(dialog).toHaveCount(0);
  await page.reload();
  await expect(page.getByText("1 shelf", { exact: true })).toBeVisible();
  await expect(dialog).toHaveCount(0);
  // The command added no history entries of its own.
  await page.goBack();
  await expect(page).toHaveURL(/\/highlights$/);
});

test("a Details from Hardcover setting opens from the search on the Review page", async ({ page }) => {
  const panel = page.getByRole("dialog", { name: "Details from Hardcover" });
  await page.goto("/review?kind=duplicate");
  await expect(page.getByRole("heading", { level: 1, name: "Review" })).toBeVisible();
  for (let i = 0; i < 2; i++) {
    await command(page, "subtitle", /subtitle/i);
    await expect(panel).toBeVisible();
    await expect(page).toHaveURL(/\/review#setting-hardcoverMetadata\.subtitle$/);
    await page.keyboard.press("Escape");
    await expect(panel).toHaveCount(0);
  }
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "Review" })).toBeVisible();
  await expect(panel).toHaveCount(0);
});

test("the log's search field follows a link that clears the search", async ({ page, request }) => {
  await addBooks(request, "harbour.epub");
  await page.goto("/settings/activity?q=Harbour");
  const field = page.getByRole("searchbox", { name: "Search the log" });
  await expect(field).toHaveValue("Harbour");
  await page.locator(".log-main").filter({ hasText: "IMP-110" }).first().click();
  await page.getByRole("link", { name: "Everything about this book" }).first().click();
  await expect(page).toHaveURL(/\/settings\/activity\?book=\d+$/);
  await expect(field).toHaveValue("");
});
