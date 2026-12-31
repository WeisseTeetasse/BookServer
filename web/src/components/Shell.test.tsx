import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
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

// The library's tabs with their own search field do without the one in the
// top bar; ⌘K still opens it there.
describe("Shell search field", () => {
  const field = () => screen.queryByRole("combobox", { name: "Search everything" }); // visible ones only
  const at = (url: string) => {
    serve(() => apiError(503));
    return renderAt(<Shell />, { url });
  };

  it.each(["/library", "/library?q=lamp", "/library/authors", "/library/series"])("is out of the way on %s", (url) => {
    at(url);
    expect(field()).not.toBeInTheDocument();
  });

  it.each(["/", "/library/shelves", "/shelves/3", "/authors/2", "/books/42", "/highlights", "/settings"])("stays on %s", (url) => {
    at(url);
    expect(field()).toBeInTheDocument();
  });

  it("opens with ⌘K on the library page, ready to type, and goes away again", async () => {
    const user = userEvent.setup();
    at("/library");
    await user.keyboard("{Meta>}k{/Meta}");
    expect(field()).toHaveFocus();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(field()).not.toBeInTheDocument());
  });
});

// The top bar logo is the same moon icon as the browser tab, from a file the
// build serves.
describe("Shell logo", () => {
  it("uses the tab icon from public/", () => {
    serve(() => apiError(503));
    const { container } = renderAt(<Shell />, { url: "/library" });
    const logo = container.querySelector<HTMLImageElement>(".brand img");
    expect(logo?.getAttribute("src")).toBe("/icons/tab.svg");
    const icons = import.meta.glob("../../public/icons/*.svg", { query: "?raw", eager: true });
    expect(Object.keys(icons)).toContain("../../public/icons/tab.svg");
  });

  it("follows the page's tab icon, which a test server changes", () => {
    serve(() => apiError(503));
    const link = Object.assign(document.createElement("link"), { rel: "icon", type: "image/svg+xml" });
    link.setAttribute("href", "/icons/test/tab.svg");
    document.head.append(link);
    try {
      const { container } = renderAt(<Shell />, { url: "/library" });
      expect(container.querySelector(".brand img")).toHaveAttribute("src", "/icons/test/tab.svg");
    } finally {
      link.remove();
    }
  });
});

describe("Shell navigation", () => {
  it("has the Stats section, marked on all of its pages", () => {
    serve(() => apiError(503));
    renderAt(<Shell />, { url: "/stats/goal" });
    const link = screen.getByRole("link", { name: "Stats" });
    expect(link).toHaveAttribute("href", "/stats");
    expect(link).toHaveAttribute("aria-current", "page");
  });
});
