// The Authors tab in WebKit with a long list: only the cards on screen are in
// the page, the last author can be scrolled to, and Back from an author deep
// in the list finds the same place. The list is made up in the browser (the
// grid only shows it), so 1,500 authors need no 1,500 books on the server.
import { expect, type Page, type Route } from "@playwright/test";
import { test, watchErrors } from "./helpers";

const N = 1500;
const author = (i: number) => ({ id: i, name: `Author ${i}`, sortName: `Author ${i}`, bookCount: 2, readCount: 1, covers: [] });

async function fakeAuthors(page: Page) {
  const fulfil = (route: Route, body: unknown) => route.fulfill({ json: body });
  await page.route(/\/api\/authors(\?.*)?$/, (r) => fulfil(r, { items: Array.from({ length: N }, (_, i) => author(i + 1)) }));
  await page.route(/\/api\/authors\/(\d+)$/, (r) => fulfil(r, author(Number(new URL(r.request().url()).pathname.split("/").pop()))));
  await page.route(/\/api\/books\?.*authorId=/, (r) => fulfil(r, { items: [], total: 0, offset: 0 }));
  await page.route(/\/api\/library\/counts\?.*authorId=/, (r) => fulfil(r, { total: 0, status: { want: 0, reading: 0, read: 0, dnf: 0 } }));
}

const cards = (page: Page) => page.locator(".grid-v .group");

test("a long author list draws only what is on screen and Back finds the same place", async ({ page }) => {
  await fakeAuthors(page);
  const errors = watchErrors(page);
  await page.goto("/library/authors");
  await expect(page.getByText(`${N.toLocaleString("en")} authors`)).toBeVisible();
  await expect(page.getByText("Author 1", { exact: true })).toBeVisible();

  // 1440 x 900: 5 or 6 columns, a few rows on screen plus 3 rows above and below.
  const bounded = async () => expect(await cards(page).count()).toBeLessThan(100);
  await bounded();

  // The last author can be reached.
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  await expect(page.getByText(`Author ${N}`, { exact: true })).toBeVisible();
  await bounded();

  // Deep in the list, open an author, come back.
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight * 0.6));
  // Right after the jump the rows from the bottom are still in the page, so
  // wait for a card that is fully on screen and remember it by its name.
  const onScreen = () =>
    page.evaluate(() => {
      const card = [...document.querySelectorAll<HTMLElement>(".grid-v .group")].find((c) => {
        const b = c.getBoundingClientRect();
        return b.top >= 150 && b.bottom <= window.innerHeight;
      });
      return card?.querySelector("b")?.textContent ?? "";
    });
  await expect.poll(onScreen).toMatch(/^Author \d+$/);
  const name = await onScreen();
  const y = await page.evaluate(() => window.scrollY);
  await page.getByText(name, { exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name })).toBeVisible();
  await page.goBack();
  await expect(page.getByText(name, { exact: true })).toBeInViewport();
  expect(Math.abs((await page.evaluate(() => window.scrollY)) - y)).toBeLessThanOrEqual(1);
  await bounded();
  errors.expectNone();
});

test("the grid keeps its columns at the 200 px minimum and gaps when the window narrows", async ({ page }) => {
  await fakeAuthors(page);
  await page.goto("/library/authors");
  await expect(page.getByText("Author 1", { exact: true })).toBeVisible();
  for (const width of [1440, 1024]) {
    await page.setViewportSize({ width, height: 800 });
    await expect(async () => {
      const m = await page.evaluate(() => {
        const row = document.querySelector<HTMLElement>(".grid-v .grid-row")!;
        const boxes = [...row.querySelectorAll<HTMLElement>(".group")].map((c) => c.getBoundingClientRect());
        return { width: row.getBoundingClientRect().width, n: boxes.length, w: boxes[0].width, gap: boxes[1].left - boxes[0].right };
      });
      expect(m.w).toBeGreaterThanOrEqual(200);
      expect(Math.round(m.gap)).toBe(26);
      // As many columns as fit: one more would be narrower than 200 px.
      expect((m.width - 26 * m.n) / (m.n + 1)).toBeLessThan(200);
    }).toPass();
  }
  const sideways = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(sideways).toBeLessThanOrEqual(0);
});
