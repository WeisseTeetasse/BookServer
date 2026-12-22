// Editing a book by hand, against the real server: what is typed is stored,
// shown everywhere and can be reset; the cover picker works in WebKit. No
// token is set here, so Hardcover's covers are made up in the browser.
import { expect } from "@playwright/test";
import { addBooks, expectKepubs, getBook, test, watchErrors } from "./helpers";

test("details edited by hand are stored, shown, and can be reset", async ({ page, request }) => {
  const errors = watchErrors(page);
  const [id] = await addBooks(request, "harbour.epub");
  await expectKepubs(request, [id]); // "EPUB" becoming "EPUB and KEPUB" moves the links beside it
  const old = await getBook(request, id);
  await page.goto(`/books/${id}`);
  await page.getByRole("button", { name: "Edit details" }).click();
  await page.getByRole("textbox", { name: "Title", exact: true }).fill("Harbour Lights, Revised");
  await page.getByRole("button", { name: "Add author" }).click();
  await page.getByRole("combobox", { name: "Author 2" }).fill("Cleo Second");
  await page.getByRole("combobox", { name: "Series name" }).fill("Made-up Harbours");
  await page.getByRole("spinbutton", { name: "Number in the series" }).fill("1.5");
  await page.getByRole("textbox", { name: "Description" }).click();
  await page.keyboard.press("Meta+a");
  await page.keyboard.type("Plain and ");
  await page.keyboard.press("Meta+b");
  await page.keyboard.type("bold");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toBeHidden();

  await expect(page.getByRole("heading", { level: 1, name: "Harbour Lights, Revised" })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "Harbour Lights, Revised" })).toBeVisible();
  const now = await getBook(request, id);
  expect(now.authors.map((a) => a.name)).toEqual([...old.authors.map((a) => a.name), "Cleo Second"]);
  expect(now.series).toMatchObject({ name: "Made-up Harbours", index: 1.5 });
  expect(now.description).toMatch(/Plain and <(b|strong)>bold<\/(b|strong)>/);

  await page.getByRole("button", { name: "Edit details" }).click();
  await page.getByRole("button", { name: "Reset title" }).click();
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("heading", { level: 1, name: old.title, exact: true })).toBeVisible();
  expect((await getBook(request, id)).series?.index).toBe(1.5); // the others stay
  errors.expectNone();
});

for (const width of [1440, 390]) {
  test(`the form and the cover picker fit at ${width} px`, async ({ page, request }) => {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    const [id] = await addBooks(request, "harbour.epub");
  await expectKepubs(request, [id]); // "EPUB" becoming "EPUB and KEPUB" moves the links beside it
    await page.route(/\/api\/books\/\d+\/covers$/, (r) =>
      r.fulfill({
        json: {
          choice: "automatic",
          linked: true,
          items: Array.from({ length: 40 }, (_, i) => ({
            source: "hardcover",
            url: `/api/books/${id}/cover?n=${i}`,
            width: 400,
            height: 600,
            main: i === 0,
            current: i === 0,
            format: "Mass Market Paperback",
            year: "1979",
            language: "German",
            publisher: "Süddeutsche Zeitung Bibliothek",
          })),
        },
      }),
    );
    await page.goto(`/books/${id}`);
    await page.getByRole("button", { name: "Edit details" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("textbox", { name: "Title", exact: true })).toBeVisible();
    const fits = () => dialog.evaluate((d) => d.scrollWidth <= d.clientWidth && d.getBoundingClientRect().right <= window.innerWidth);
    expect(await fits()).toBe(true);
    if (process.env.E2E_SHOTS) await page.waitForTimeout(400).then(() => page.screenshot({ path: `${process.env.E2E_SHOTS}/edit-${width}.png` }));
    await dialog.getByRole("button", { name: /Change cover/ }).click();
    await expect(dialog.getByRole("button", { name: /Hardcover’s main cover/ })).toBeVisible();
    expect(await fits()).toBe(true);
    if (process.env.E2E_SHOTS) await page.screenshot({ path: `${process.env.E2E_SHOTS}/covers-${width}.png` });
  });
}
