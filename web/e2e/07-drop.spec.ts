// Dropping several EPUBs onto the window in WebKit (Safari's engine). The
// browser's file entries cannot read these files (WebKit answers
// NotFoundError, as Safari did for a multi-file drop from Finder), so this
// only passes if the drop reads the files themselves.
import { readFileSync } from "node:fs";
import { expect } from "@playwright/test";
import { asOnHomeNetwork, epub, importedIds, test, uploadJob, watchErrors } from "./helpers";

test("several EPUBs dropped on the window are all added to the library", async ({ page, request }) => {
  const errors = watchErrors(page);
  await asOnHomeNetwork(page);
  await page.goto("/library");
  const names = ["drop-north.epub", "drop-south.epub"];
  const files = names.map((name) => ({
    name,
    b64: readFileSync(epub(name)).toString("base64"),
  }));
  const drop = () => page.evaluate((files) => {
    const dt = new DataTransfer();
    for (const f of files) {
      const bytes = Uint8Array.from(atob(f.b64), (c) => c.charCodeAt(0));
      dt.items.add(new File([bytes], f.name, { type: "application/epub+zip" }));
    }
    document.body.dispatchEvent(new DragEvent("dragenter", { bubbles: true, cancelable: true, dataTransfer: dt }));
    document.body.dispatchEvent(new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: dt }));
    document.body.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
  }, files);
  await importedIds(request, await uploadJob(page, drop), names);
  for (const title of ["North Window", "South Window"]) {
    await expect(page.getByText(title, { exact: true }).first()).toBeVisible({ timeout: 20_000 });
  }
  await expect(page.getByText("Drop to add to your library")).toBeHidden();
  errors.expectNone();
});
