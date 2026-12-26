// "Open book" opens the reader in a window of its own, except in the app
// started from the Home Screen: there a new window would be a Safari sheet with
// its address bar (owner, 2026-12-26: reading without the browser's bars).
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it } from "vitest";
import { OpenBook } from "./OpenBook";

const link = () => {
  render(
    <MemoryRouter>
      <OpenBook id={7} />
    </MemoryRouter>,
  );
  return screen.getByRole("link", { name: "Open book" });
};

afterEach(() => {
  delete (navigator as Navigator & { standalone?: boolean }).standalone;
});

it("opens a window of its own in Safari", () => {
  expect(link()).toHaveAttribute("target", "_blank");
});

it("stays in the same window when started from the Home Screen", () => {
  Object.defineProperty(navigator, "standalone", { value: true, configurable: true });
  const a = link();
  expect(a).toHaveAttribute("href", "/read/7");
  expect(a).not.toHaveAttribute("target");
});
