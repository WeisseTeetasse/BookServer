// The server stops answering while a page is open (pass 6, bug 3): what is on
// screen stays, and so does what was typed. The live stream stays up, so a
// library event makes the page ask again; the browser refuses those requests.
import { expect, type Page } from "@playwright/test";
import { addBooks, test } from "./helpers";

/** Refuses every request; `givenUp` waits until the page has tried `path` for the last time (once and two retries). */
async function cut(page: Page) {
  const tries = new Map<string, number>();
  await page.route("**/api/**", (r) => {
    const { pathname } = new URL(r.request().url());
    tries.set(pathname, (tries.get(pathname) ?? 0) + 1);
    return r.abort();
  });
  return {
    givenUp: async (path: string) => {
      await expect.poll(() => tries.get(path) ?? 0, { timeout: 15_000 }).toBeGreaterThanOrEqual(3);
      await page.waitForTimeout(300); // for the page to show it
    },
  };
}

test("a book page and its edit form survive a dropped connection", async ({ page, request }) => {
  const [id] = await addBooks(request, "harbour.epub");
  await page.goto(`/books/${id}`);
  await page.getByRole("button", { name: "Edit details" }).click();
  const title = page.getByRole("textbox", { name: "Title", exact: true });
  await title.fill("Typed text");
  const net = await cut(page);
  await request.patch(`/api/books/${id}/reading`, { data: { rating: 3 } });
  await net.givenUp(`/api/books/${id}`);
  await expect(title).toHaveValue("Typed text");
  await page.unroute("**/api/**");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Typed text" })).toBeVisible();
});

test("the library's covers stay through a dropped connection", async ({ page, request }) => {
  const [id] = await addBooks(request, "harbour.epub");
  await page.goto("/library");
  const tile = page.getByTitle(/^Harbour Lights/).first();
  await expect(tile).toBeVisible();
  const net = await cut(page);
  await request.patch(`/api/books/${id}/reading`, { data: { rating: 4 } });
  await net.givenUp("/api/books");
  await expect(tile).toBeVisible();
});

test("the Highlights page stops asking for more while the server is down", async ({ page }) => {
  const quote = (id: number) => ({
    id, bookId: 1, bookTitle: "Quiet Harbour", authors: ["Ada Example"], coverVersion: 1, kind: "highlight", text: `Made-up line ${id}`,
    starred: false, deviceName: "Kobo", createdAt: "2026-12-10T10:00:00Z", updatedAt: "2026-12-10T10:00:00Z", onHardcover: false, hardcoverLinked: false,
  });
  let down = true;
  let asked = 0;
  await page.route("**/api/highlights?**", (r) => {
    const offset = Number(new URL(r.request().url()).searchParams.get("offset") ?? 0);
    if (offset > 0) asked++;
    if (offset > 0 && down) return r.abort();
    return r.fulfill({ json: { items: [1, 2, 3].map((n) => quote(offset + n)), total: 9 } });
  });
  await page.goto("/highlights");
  const alert = page.getByRole("alert");
  await expect(alert).toContainText("Could not load more", { timeout: 15_000 });
  expect(asked).toBe(3); // once and two retries
  await page.waitForTimeout(4000);
  expect(asked).toBe(3);
  await expect(page.getByText("Made-up line 1")).toBeVisible();
  down = false;
  await alert.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByText("Made-up line 9")).toBeVisible();
  await expect(alert).toHaveCount(0);
});
