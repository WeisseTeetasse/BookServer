// Highlights made in the web reader, for the Kobo: the choice on the Kobo page.
import { expect } from "@playwright/test";
import { addBooks, expectKepubs, test, watchErrors } from "./helpers";
import type { components } from "../src/api/schema";

type Settings = components["schemas"]["KoboSettings"];

test("web highlights go nowhere until one book is chosen, and the choice stays", async ({ page, request }) => {
  const errors = watchErrors(page);
  const settings = async () => ((await (await request.get("/api/kobo")).json()) as { settings: Settings }).settings;
  const [id] = await addBooks(request, "lighthouse.epub");
  await expectKepubs(request, [id]);
  const { chapters } = (await (await request.get(`/api/reader/${id}`)).json()) as { chapters: { file: string }[] };
  let at: unknown;
  for (const f of chapters) {
    const res = await request.get(`/api/reader/${id}/find?q=${encodeURIComponent('"every wave"')}&file=${encodeURIComponent(f.file)}&match=0`);
    if (res.ok()) at = at ?? (await res.json());
  }
  const made = await request.post(`/api/reader/${id}/highlights`, {
    data: { id: "3b241101-e2bb-4255-8caf-4136c566a962", text: "every wave", range: at },
  });
  expect(made.status()).toBe(200);
  const title = ((await (await request.get(`/api/books/${id}`)).json()) as { title: string }).title;

  try {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings/kobo");
    const choice = page.getByRole("combobox", { name: "Send web reader highlights to the Kobo" });
    await expect(choice).toHaveValue("off");
    const saved = page.waitForResponse((r) => r.request().method() === "PUT" && r.url().endsWith("/api/kobo/settings"));
    await choice.selectOption({ label: title });
    expect((await saved).status()).toBe(200);
    expect(await settings()).toMatchObject({ webHighlights: "book", webHighlightsBookId: id });
    await expect(page.getByText("1 waiting for the next sync")).toBeVisible();

    await page.reload();
    await expect(choice).toHaveValue(String(id));
    const b = (await choice.boundingBox())!;
    expect(b.x + b.width, "inside a phone's screen").toBeLessThanOrEqual(390);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  } finally {
    await request.put("/api/kobo/settings", { data: { ...(await settings()), webHighlights: "off", webHighlightsBookId: undefined } });
  }
  errors.expectNone();
});
