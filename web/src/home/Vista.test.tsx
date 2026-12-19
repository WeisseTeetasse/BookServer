// The home banner: the featured book's author and series lead to their pages, as on the book page.
import { screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { Vista } from "./Vista";
import { apiError, serve } from "../test/http";
import { book, page } from "../test/data";
import { renderAt } from "../test/render";

const show = (b: Parameters<typeof book>[0]) => {
  serve({
    "GET /api/books": page([book(b)]),
    "GET /api/prefs/web.home.featured": () => apiError(404, "not found"), // never chosen
  });
  renderAt(<Vista />);
};

it("links every author and the series", async () => {
  show({
    id: 7,
    title: "Salt Road",
    status: "reading",
    authors: [{ id: 2, name: "Ada Example" }, { id: 3, name: "Bo Sample" }],
    series: { id: 5, name: "Tide Cycle", index: 3 },
  });
  expect(await screen.findByRole("link", { name: "Ada Example" })).toHaveAttribute("href", "/authors/2");
  expect(screen.getByRole("link", { name: "Bo Sample" })).toHaveAttribute("href", "/authors/3");
  expect(screen.getByRole("link", { name: "Tide Cycle" })).toHaveAttribute("href", "/series/5");
  expect(document.querySelector(".by")).toHaveTextContent("Ada Example, Bo Sample · Tide Cycle 3");
});

it("shows only the author for a book without a series", async () => {
  show({ id: 7, status: "reading", authors: [{ id: 2, name: "Ada Example" }], series: undefined });
  await screen.findByRole("link", { name: "Ada Example" });
  expect(document.querySelector(".by")).toHaveTextContent(/^Ada Example$/);
});
