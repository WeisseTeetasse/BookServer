// The book page against the real server: status and rating changes are
// stored (they survive a reload) and shelves made here hold the book.
import { expect, test } from "@playwright/test";
import { bookId, watchErrors } from "./helpers";

test("status and rating are saved on the server", async ({ page, request }) => {
  const errors = watchErrors(page);
  const id = await bookId(request, "Harbour Lights");
  await page.goto(`/books/${id}`);
  await expect(page.getByRole("heading", { level: 1, name: "Harbour Lights" })).toBeVisible();
  const status = page.getByRole("radiogroup", { name: "Reading status" });
  await status.getByRole("radio", { name: /^Reading/ }).click();
  await page.getByRole("group", { name: "Rating" }).getByRole("button", { name: "4.5 stars" }).click();
  // Stored on the server (not only in the page's cache) ...
  await expect
    .poll(async () => {
      const b = await (await request.get(`/api/books/${id}`)).json();
      return `${b.status} ${b.rating}`;
    })
    .toBe("reading 4.5");
  // ... and shown again after a reload.
  await page.reload();
  await expect(status.getByRole("radio", { name: /^Reading/ })).toHaveAttribute("aria-checked", "true");
  errors.expectNone();
});

test("marking a book read puts it at 100 %", async ({ page, request }) => {
  const id = await bookId(request, "The Orchard Year");
  await page.goto(`/books/${id}`);
  await page.getByRole("radiogroup", { name: "Reading status" }).getByRole("radio", { name: "Read", exact: true }).click();
  await expect
    .poll(async () => {
      const b = await (await request.get(`/api/books/${id}`)).json();
      return `${b.status} ${b.progress}`;
    })
    .toBe("read 1");
});

test("a shelf made on the book page holds the book and is listed", async ({ page, request }) => {
  const errors = watchErrors(page);
  const id = await bookId(request, "The Lighthouse Keeper");
  await page.goto(`/books/${id}`);
  await page.getByRole("button", { name: "Add to shelf" }).click();
  await page.getByRole("textbox", { name: "Name of a new shelf" }).fill("Sea Books");
  await page.getByRole("button", { name: "Create" }).click();
  const chip = page.getByRole("link", { name: "Sea Books" });
  await expect(chip).toBeVisible();
  await chip.click();
  await expect(page).toHaveURL(/\/shelves\/\d+$/);
  await expect(page.getByText("The Lighthouse Keeper", { exact: true }).first()).toBeVisible();
  await page.goto("/library/shelves");
  await expect(page.getByText("Sea Books").first()).toBeVisible();
  errors.expectNone();
});
