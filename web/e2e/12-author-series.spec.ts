// The author page sorted by series, in WebKit: groups stand apart, the path's
// circles sit under their covers, nothing sticks out sideways, and Back finds
// the same place. The books are made up in the browser.
import { expect, type Page } from "@playwright/test";
import { test, watchErrors } from "./helpers";

const SIZES = [3, 3, 14, 1, 5, 2, 8, 3, 4, 6, 1, 7, 3, 5]; // the last group has no series
const books = SIZES.flatMap((n, g) =>
  Array.from({ length: n }, (_, i) => ({
    id: g * 100 + i + 1,
    uuid: `00000000-0000-4000-8000-${String(g * 100 + i + 1).padStart(12, "0")}`,
    title: `Book ${g}-${i + 1}`,
    authors: [{ id: 1, name: "Ada Example" }],
    status: i === 0 ? "read" : "want",
    addedAt: "2026-12-01T10:00:00Z",
    ...(g < SIZES.length - 1 ? { series: { id: g + 1, name: g === 3 ? "The Remarkably Long Series Name" : `Series ${g + 1}`, index: i + 1 } } : {}),
  })),
);

async function open(page: Page) {
  await page.route(/\/api\/authors\/1$/, (r) => r.fulfill({ json: { id: 1, name: "Ada Example", sortName: "Example, Ada", bookCount: books.length, readCount: 0, covers: [] } }));
  await page.route(/\/api\/books\?.*authorId=/, (r) => r.fulfill({ json: { items: books, total: books.length, offset: 0 } }));
  await page.route(/\/api\/library\/counts\?.*authorId=/, (r) => r.fulfill({ json: { total: books.length, status: { want: books.length, reading: 0, read: 0, dnf: 0 } } }));
  await page.goto("/authors/1");
  await expect(page.getByRole("region", { name: "Series 1", exact: true })).toBeVisible();
}

for (const width of [1600, 1024, 390]) {
  test(`groups are apart and nothing sticks out at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await open(page);
    const m = await page.evaluate(() => {
      const box = (e: Element) => e.getBoundingClientRect();
      const grid = box(document.querySelector(".spath")!);
      const rows = [...document.querySelectorAll(".spath .grid-row")].map((row) =>
        [...row.querySelectorAll(".spath-run")].map((run) => ({
          left: box(run).left,
          right: box(run).right,
          off: Math.max(
            ...[...run.querySelectorAll(".tile")].map((t) => {
              const c = box(t.querySelector(".cv")!);
              const d = box(t.querySelector(".spath-dot")!);
              return Math.abs((c.left + c.right) / 2 - (d.left + d.right) / 2);
            }),
          ),
          tops: [...run.querySelectorAll(".cv")].map((c) => Math.round(box(c).top)),
        })),
      );
      return { left: grid.left, right: grid.right, rows, gap: [...document.querySelectorAll(".spath-books .tile")].slice(0, 2).map((t) => box(t)) };
    });
    const inGroup = m.gap[1].left - m.gap[0].right;
    for (const row of m.rows) {
      expect(new Set(row.flatMap((r) => r.tops)).size).toBe(1); // covers of a row line up
      row.forEach((run, i) => {
        expect(run.off).toBeLessThan(1);
        expect(run.left).toBeGreaterThanOrEqual(m.left - 0.5);
        expect(run.right).toBeLessThanOrEqual(m.right + 0.5);
        if (i) expect(run.left - row[i - 1].right).toBeGreaterThan(inGroup * 1.5);
      });
    }
    // The grid's own part of the page causes no sideways scrolling.
    const wide = await page.evaluate(() => {
      const el = document.querySelector<HTMLElement>(".spath")!;
      const before = document.documentElement.scrollWidth;
      el.style.display = "none";
      const without = document.documentElement.scrollWidth;
      el.style.display = "";
      return before - without;
    });
    expect(wide).toBeLessThanOrEqual(0);
  });
}

test("Back from a book deep in the page finds the same place", async ({ page }) => {
  const errors = watchErrors(page, [/\/api\/books\/\d+/]);
  await page.setViewportSize({ width: 1024, height: 800 });
  await open(page);
  await page.evaluate(() => window.scrollTo(0, 1500));
  const onScreen = () =>
    page.evaluate(() => {
      const t = [...document.querySelectorAll<HTMLElement>(".spath .tile")].find((c) => {
        const b = c.getBoundingClientRect();
        return b.top >= 100 && b.bottom <= window.innerHeight;
      });
      return t?.querySelector("b")?.textContent ?? "";
    });
  await expect.poll(onScreen).toMatch(/^Book \d+-\d+$/);
  const name = await onScreen();
  const y = await page.evaluate(() => window.scrollY);
  const title = page.locator(".spath .tile b").getByText(name, { exact: true });
  await title.click();
  await expect(page).toHaveURL(/\/books\/\d+$/);
  await page.goBack();
  await expect(title).toBeInViewport();
  expect(Math.abs((await page.evaluate(() => window.scrollY)) - y)).toBeLessThanOrEqual(1);
  errors.expectNone();
});
