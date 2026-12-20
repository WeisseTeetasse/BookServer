// Changes the server does not take: the app says so and keeps what was on
// screen (pass 4, findings 12 and 13). Failures are made in the browser, so
// the real server keeps its data and the second try goes through.
import { expect } from "@playwright/test";
import { addBooks, test, watchErrors } from "./helpers";

const shot = (name: string, width: number) => (process.env.E2E_SHOTS ? `${process.env.E2E_SHOTS}/${name}-${width}.png` : undefined);

test("taking books off a shelf and deleting it fail, then work", async ({ page, request }) => {
  const errors = watchErrors(page, [/^HTTP 500 DELETE \/api\/shelves\//, /^no answer \(.*\) POST \/api\/shelves\/\d+\/books\/remove$/]);
  const bookIds = await addBooks(request, "lighthouse.epub");
  const shelf = await (await request.post("/api/shelves", { data: { name: "Beach", kind: "manual", bookIds } })).json();
  await page.goto(`/shelves/${shelf.id}`);
  await page.getByRole("button", { name: "Select", exact: true }).click();
  await page.getByTitle(/^The Lighthouse Keeper,/).click();
  const bar = page.getByRole("toolbar", { name: "Selected books" });

  // No answer at all.
  await page.route("**/books/remove", (r) => r.abort());
  await bar.getByRole("button", { name: "Take off this shelf" }).click();
  const alert = page.getByRole("alert");
  await expect(alert).toContainText("Nothing was taken off “Beach”");
  await expect(alert).toContainText("The server did not answer.");
  await expect(bar.getByText("1 selected")).toBeVisible();
  const path = shot("failure", page.viewportSize()!.width);
  if (path) await page.screenshot({ path, animations: "disabled" });
  await page.unroute("**/books/remove");
  await alert.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByText("An empty shelf")).toBeVisible();
  await expect(alert).toHaveCount(0);
  await expect(bar.getByText("Pick books")).toBeVisible();

  // A server error: the dialog stays, with the reason.
  const url = `**/api/shelves/${shelf.id}`;
  await page.route(url, (r) => (r.request().method() === "DELETE" ? r.fulfill({ status: 500, json: { error: "disk full" } }) : r.continue()));
  await page.getByRole("button", { name: "Delete shelf" }).click();
  const dlg = page.getByRole("alertdialog");
  await dlg.getByRole("button", { name: "Delete shelf" }).click();
  await expect(dlg.getByRole("alert")).toHaveText("The shelf was not deleted: disk full");
  await expect(page).toHaveURL(new RegExp(`/shelves/${shelf.id}$`));
  const path2 = shot("failure-dialog", page.viewportSize()!.width);
  if (path2) await page.screenshot({ path: path2 });
  await page.unroute(url);
  await dlg.getByRole("button", { name: "Delete shelf" }).click();
  await expect(page).toHaveURL(/\/library\/shelves$/);
  expect((await request.get(`/api/shelves/${shelf.id}`)).status()).toBe(404);
  errors.expectNone();
});
