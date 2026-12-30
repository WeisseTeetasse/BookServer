// The top-bar search in WebKit: ⌘K, results by name, the panel stays inside
// the window (it ran off the right edge in Safari, commit a194c40), and
// search inside the books finds words from the text.
import { expect } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

test("⌘K finds a book by name and opens it", async ({ page, request }) => {
  const errors = watchErrors(page);
  const [id] = await addBooks(request, "orchard.epub", "harbour.epub");
  await page.goto("/");
  await page.keyboard.press("Meta+k");
  const field = page.getByRole("combobox", { name: "Search everything" });
  await expect(field).toBeFocused();
  await field.fill("orchard");
  const panel = page.getByRole("listbox");
  await expect(panel.getByText("The Orchard Year").first()).toBeVisible();
  await field.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "The Orchard Year" })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`/books/${id}$`));
  errors.expectNone();
});

for (const width of [1440, 1100, 900]) {
  test(`the results panel stays inside a ${width} px window`, async ({ page, request }) => {
    await addBooks(request, "harbour.epub");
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

// The library has its own search field, so the top bar's only shows while ⌘K has it open.
test("the library page shows one search field, and ⌘K still opens the global one", async ({ page }) => {
  await page.goto("/library");
  await expect(page.getByRole("searchbox", { name: "Search the library" })).toBeVisible();
  const global = page.getByRole("combobox", { name: "Search everything" });
  await expect(global).toBeHidden();
  await page.keyboard.press("Meta+k");
  await expect(global).toBeFocused();
  await global.press("Escape");
  await expect(global).toBeHidden();
  await page.goto("/highlights");
  await expect(global).toBeVisible();
});

// Size and place as in the Vista design: at most 320 px wide, as tall as the
// nav pill, on the right of the bar after the empty space (not next to the nav).
for (const width of [1440, 1100, 1021]) {
  test(`the search field sits on the right at Vista's size in a ${width} px window`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const field = (await page.locator(".sbox-field").boundingBox())!;
    const nav = (await page.locator(".topbar .nav").boundingBox())!;
    expect(field.width).toBeLessThanOrEqual(320);
    expect(field.width).toBeGreaterThanOrEqual(180);
    expect(field.height).toBe(nav.height);
    // Right half of the bar, after the empty space that follows the nav.
    const grow = (await page.locator(".topbar > .grow").boundingBox())!;
    expect(grow.x).toBeGreaterThanOrEqual(nav.x + nav.width);
    expect(field.x).toBeGreaterThanOrEqual(grow.x + grow.width);
    expect(field.x).toBeGreaterThan(width / 2);
  });
}

// Review joins the nav while something waits, and Home adds its Arrange button.
test("the search field keeps a usable width next to a full nav", async ({ page }) => {
  await page.route("**/api/review/counts", (r) => r.fulfill({ json: { total: 12, byKind: {} } }));
  for (const width of [1440, 1341, 1340, 1121, 1120, 901]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    await expect(page.getByRole("link", { name: "Review 12" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Arrange" })).toBeVisible();
    expect((await page.locator(".sbox-field").boundingBox())!.width, `${width} px`).toBeGreaterThanOrEqual(180);
  }
});

test("search inside the books finds words from the text", async ({ page, request }) => {
  const [id] = await addBooks(request, "harbour.epub", "orchard.epub");
  // The text index is built in the background, some seconds after the import.
  await expect
    .poll(async () => {
      const found = (await (await request.get("/api/search/text?q=ferry")).json()) as { items: { book: { id: number } }[] };
      return found.items.map((i) => i.book.id);
    }, { timeout: 20_000 })
    .toEqual([id]);
  await page.goto("/");
  const field = page.getByRole("combobox", { name: "Search everything" });
  await field.fill("in:ferry");
  await expect(page.getByRole("listbox").getByText("Harbour Lights").first()).toBeVisible();
});

test("inside the books, the arrows and the mouse get past the first 30", async ({ page, request }) => {
  const errors = watchErrors(page);
  const [id] = await addBooks(request, "harbour.epub");
  // Many matches without many books: the server's answer, with made-up items.
  const { book } = (await (await request.get("/api/search?q=harbour")).json()).groups[0].items[0];
  await page.route("**/api/search/text?*", (route) => {
    const p = new URL(route.request().url()).searchParams;
    const offset = Number(p.get("offset"));
    const total = 70;
    const items = Array.from({ length: Math.min(30, total - offset) }, (_, i) => {
      const n = offset + i + 1;
      return {
        book: { ...book, id: n === 31 ? id : 100_000 + n, title: `Find ${n}` },
        chapters: 1,
        snippets: [{ page: 1, parts: [{ text: "the ferry", hit: true }] }],
      };
    });
    return route.fulfill({
      json: { query: p.get("q"), total, offset, items, index: { books: 70, indexed: 70, failed: 0, pages: 70, textBytes: 1, sizeBytes: 1 } },
    });
  });
  await page.goto("/");
  const field = page.getByRole("combobox", { name: "Search everything" });
  const panel = page.getByRole("listbox");
  await field.fill("in:ferry");
  await expect(panel.getByText("30 of 70 books")).toBeVisible();
  // Mouse: the row is at the end of the list; the field keeps the keyboard.
  await panel.getByText("Show more books").click();
  await expect(panel.getByText("60 of 70 books")).toBeVisible();
  await expect(field).toBeFocused();
  await expect(panel.getByRole("option", { selected: true })).toContainText("Find 31");
  await expect(panel.getByRole("option", { selected: true })).toBeInViewport();
  // Keyboard: on to the next row, and to the last page.
  for (let i = 0; i < 30; i++) await field.press("ArrowDown");
  await expect(panel.getByText("Show more books")).toBeInViewport();
  await field.press("Enter");
  await expect(panel.getByText("70 books", { exact: true })).toBeAttached();
  await expect(panel.getByRole("option", { selected: true })).toContainText("Find 61");
  // Back up to book 31 and open it.
  for (let i = 0; i < 30; i++) await field.press("ArrowUp");
  await field.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/books/${id}\\?find=ferry$`));
  errors.expectNone();
});
