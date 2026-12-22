// Settings > Kobo, Recent activity: the books last sent, with what the server
// says about each (waiting for the Kobo to confirm it, removed there).
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { KoboActivity } from "./KoboActivity";
import type { components } from "../api/schema";
import { serve } from "../test/http";
import { renderAt } from "../test/render";

type Sent = components["schemas"]["KoboSentBook"];
const at = new Date().toISOString();
const book = (bookId: number, title: string, p: Partial<Sent> = {}): Sent => ({
  bookId, title, deviceId: 1, deviceName: "Libra", syncedAt: at, removedOnKobo: false, waiting: false, ...p,
});

describe("Recently sent to the Kobo", () => {
  it("says which books the Kobo has yet to confirm and which were removed on it", async () => {
    serve({
      "GET /api/kobo/activity": { recentBooks: [book(1, "On its way", { waiting: true }), book(2, "Arrived"), book(3, "Removed", { removedOnKobo: true })], log: [] },
      "GET /api/kobo": {
        settings: { proxyStore: true, highlights: true }, setupSteps: [], kepub: { books: 3, ready: 3, pending: 0, failed: [] },
        webHighlights: { waiting: 0, sent: 0, onKobo: 0, failed: 0, books: [] },
        devices: [{ id: 1, name: "Libra", apiEndpoints: [], bookCount: 2, createdAt: at, lastSyncAt: at }],
      },
    });
    renderAt(<KoboActivity />);
    const note = async (title: string) => (await screen.findByText(title, { selector: "b" })).closest("a")!.querySelector("small")!.textContent;
    expect(await note("On its way")).toMatch(/ · waiting for the Kobo to confirm$/);
    expect(await note("Arrived")).not.toContain("·");
    expect(await note("Removed")).toMatch(/ · removed on the Kobo$/);
  });
});
