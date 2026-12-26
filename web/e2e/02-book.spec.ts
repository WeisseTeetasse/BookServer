// The book page against the real server: status and rating changes are
// stored (they survive a reload), the page's own figures load, and shelves
// made here hold the book.
import { expect, type Page } from "@playwright/test";
import { addBooks, getBook, test, watchErrors } from "./helpers";

/** The status is a pill in the banner; it opens the four statuses. */
async function pickStatus(page: Page, name: string | RegExp) {
  await page.locator(".bp-ban").getByRole("button", { name: /Want to read|Reading|Read|DNF/ }).click();
  await page.getByRole("radiogroup", { name: "Reading status" }).getByRole("radio", { name, exact: typeof name === "string" }).click();
}

test("status and rating are saved on the server", async ({ page, request }) => {
  const errors = watchErrors(page);
  const [id] = await addBooks(request, "harbour.epub");
  await page.goto(`/books/${id}`);
  await expect(page.getByRole("heading", { level: 1, name: "Harbour Lights" })).toBeVisible();
  await pickStatus(page, "Read");
  // A Read book is rated with the big stars in the banner.
  await page.getByRole("group", { name: "Rating" }).getByRole("button", { name: "4.5 stars" }).click();
  // Stored on the server (not only in the page's cache) ...
  await expect
    .poll(async () => {
      const b = await getBook(request, id);
      return `${b.status} ${b.rating}`;
    })
    .toBe("read 4.5");
  // ... and shown again after a reload, with the figures of a finished read.
  await page.reload();
  await expect(page.getByText("Your rating · 4.5")).toBeVisible();
  await expect(page.locator(".bp-ban").getByText("Finished", { exact: true })).toBeVisible();
  errors.expectNone();
});

test("marking a book read puts it at 100 %", async ({ page, request }) => {
  const [id] = await addBooks(request, "orchard.epub");
  await page.goto(`/books/${id}`);
  await pickStatus(page, "Read");
  await expect
    .poll(async () => {
      const b = await getBook(request, id);
      return `${b.status} ${b.progress}`;
    })
    .toBe("read 1");
});

test("a shelf made for a picked book holds it, and the book page names it", async ({ page, request }) => {
  const errors = watchErrors(page);
  const [id] = await addBooks(request, "lighthouse.epub");
  await page.goto("/library");
  await page.getByRole("button", { name: "Select", exact: true }).click();
  await page.getByTitle(/^The Lighthouse Keeper/).first().click();
  await page.getByRole("toolbar", { name: "Selected books" }).getByRole("button", { name: /shelf/i }).click();
  await page.getByRole("textbox", { name: "Name of a new shelf" }).fill("Sea Books");
  await page.getByRole("button", { name: "Create" }).click();
  await expect.poll(async () => (await (await request.get(`/api/books/${id}/shelves`)).json()).items.length).toBe(1);
  await page.goto(`/books/${id}`);
  const chip = page.getByRole("link", { name: "Sea Books" });
  await expect(chip).toBeVisible();
  await chip.click();
  await expect(page).toHaveURL(/\/shelves\/\d+$/);
  await expect(page.getByText("The Lighthouse Keeper", { exact: true }).first()).toBeVisible();
  await page.goto("/library/shelves");
  await expect(page.getByText("Sea Books").first()).toBeVisible();
  errors.expectNone();
});
