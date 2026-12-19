// Icons: the Highlights icon is a highlighter pen. The old pair of quote
// marks looked like "SS" runes at nav size and the owner wants it gone for good.
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Icon } from "./Icon";
import { Icon as LibraryIcon } from "../library/icons";
import highlightsWidget from "../widgets/highlights/Highlights";

const OLD_QUOTE_GLYPH = "M5 11h4v4.5c0 2.2-1.3 3.6-3.6 4M5 11c0-3 1.2-5 4-6";

/** Every source file under src except tests, by path. */
const sources = import.meta.glob<string>(["../**/*.{ts,tsx}", "!../**/*.test.*"], {
  query: "?raw",
  import: "default",
  eager: true,
});

describe("Highlights icon", () => {
  it("draws a highlighter in both icon sets", () => {
    for (const C of [Icon, LibraryIcon]) {
      const { container, unmount } = render(<C name="highlighter" />);
      expect(container.querySelectorAll("svg path").length).toBe(4);
      unmount();
    }
  });

  it("is the Highlights widget's icon", () => {
    expect(highlightsWidget.icon).toBe("highlighter");
  });

  it("no source file draws the old quote marks any more", () => {
    const files = Object.entries(sources);
    expect(files.length).toBeGreaterThan(50);
    const hits = files.filter(([, text]) => text.includes(OLD_QUOTE_GLYPH)).map(([f]) => f);
    expect(hits).toEqual([]);
  });
});
