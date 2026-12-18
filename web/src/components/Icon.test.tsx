// Icons: the Highlights icon is a highlighter pen. The old pair of quote
// marks looked like "SS" runes at nav size and the owner wants it gone for good.
import { readdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Icon } from "./Icon";
import { Icon as LibraryIcon } from "../library/icons";
import highlightsWidget from "../widgets/highlights/Highlights";

const OLD_QUOTE_GLYPH = "M5 11h4v4.5c0 2.2-1.3 3.6-3.6 4M5 11c0-3 1.2-5 4-6";

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((n) => {
    const p = path.join(dir, n);
    return statSync(p).isDirectory() ? sources(p) : /\.tsx?$/.test(n) && !/\.test\./.test(n) ? [p] : [];
  });
}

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
    const hits = sources(path.resolve(__dirname, "..")).filter((f) => readFileSync(f, "utf8").includes(OLD_QUOTE_GLYPH));
    expect(hits).toEqual([]);
  });
});
