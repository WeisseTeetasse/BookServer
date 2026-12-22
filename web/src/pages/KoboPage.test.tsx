// The Kobo settings page: the minutes until an opened book counts as being read.
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { KoboPage } from "./KoboPage";
import type { KoboSettings } from "../api/kobo";
import { json, noAnswer, serve, write, writes } from "../test/http";
import { renderAt } from "../test/render";

function setup() {
  let settings: KoboSettings = { proxyStore: true, highlights: true, readingMinutes: 5, rereadMinutes: 30 };
  serve((r) => {
    if (r.method === "GET" && r.path === "/api/kobo")
      return json({ settings, devices: [], setupSteps: [], kepub: { books: 0, ready: 0, pending: 0, failed: [] } });
    if (r.method === "GET" && r.path === "/api/kobo/activity") return json({ devices: [], recentBooks: [], log: [] });
    if (r.method === "PUT" && r.path === "/api/kobo/settings") return json((settings = r.body as KoboSettings));
    return noAnswer(r);
  });
  renderAt(<KoboPage />, { url: "/settings/kobo", path: "/settings/kobo" });
  return userEvent.setup();
}

const reading = () => screen.findByRole("spinbutton", { name: /becomes Reading after/ });
const again = () => screen.findByRole("spinbutton", { name: /rereading after/ });

describe("minutes until a look is reading", () => {
  it("shows them and saves a new number with Enter, keeping the other settings", async () => {
    const user = setup();
    await waitFor(async () => expect(await reading()).toHaveValue(5));
    expect(await again()).toHaveValue(30);
    await user.clear(await again());
    await user.type(await again(), "45{Enter}");
    await waitFor(() =>
      expect(writes()).toEqual([
        write("PUT", "/api/kobo/settings", { proxyStore: true, highlights: true, readingMinutes: 5, rereadMinutes: 45 }),
      ]),
    );
    expect(await again()).toHaveValue(45);
  });

  it.each(["", "0", "241", "2.5"])("%j is not saved; the old number comes back", async (typed) => {
    setup();
    await waitFor(async () => expect(await reading()).toHaveValue(5));
    const field = await reading();
    fireEvent.change(field, { target: { value: typed } });
    fireEvent.blur(field);
    expect(field).toHaveValue(5);
    expect(writes()).toEqual([]);
  });
});
