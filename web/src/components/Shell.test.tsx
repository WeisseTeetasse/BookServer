import { describe, expect, it } from "vitest";
import { Shell } from "./Shell";
import { apiError, serve } from "../test/http";
import { renderAt } from "../test/render";

// The landscape band sits behind the top bar on ordinary pages; home has its
// own big landscape and a book page its own cover-tinted banner.
describe("Shell landscape band", () => {
  const band = (url: string) => {
    serve(() => apiError(503));
    const { container, unmount } = renderAt(<Shell />, { url });
    const has = container.querySelector(".shell-band") !== null;
    unmount();
    return has;
  };

  it("shows on ordinary pages", () => {
    expect(band("/library")).toBe(true);
    expect(band("/settings")).toBe(true);
    expect(band("/shelves/3")).toBe(true);
  });

  it("is left out on home and on book pages", () => {
    expect(band("/")).toBe(false);
    expect(band("/books/42")).toBe(false);
    expect(band("/books/42?find=lamp")).toBe(false);
  });
});
