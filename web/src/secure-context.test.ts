// The server is opened over plain http on the home network (not HTTPS, not
// localhost), so the page is not a "secure context". APIs that browsers only
// offer there are undefined, and code that calls them breaks silently: every
// upload once failed because of crypto.randomUUID. Keep them out of the UI.
import { readdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

const SECURE_ONLY = [/crypto\.randomUUID/, /crypto\.subtle/, /navigator\.serviceWorker/, /navigator\.clipboard/];
/** The one place allowed to use the clipboard API, with a fallback for http. */
const ALLOWED = new Set(["components/clipboard.ts"]);

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((n) => {
    const p = path.join(dir, n);
    return statSync(p).isDirectory() ? sources(p) : /\.tsx?$/.test(n) && !/\.test\.|\.d\.ts$/.test(n) ? [p] : [];
  });
}

describe("secure-context-only APIs", () => {
  it("are not used by the UI", () => {
    const hits = sources(__dirname).filter((f) => !ALLOWED.has(path.relative(__dirname, f))).flatMap((f) => {
      const text = readFileSync(f, "utf8");
      return SECURE_ONLY.filter((r) => r.test(text)).map((r) => `${path.relative(__dirname, f)}: ${r.source}`);
    });
    expect(hits).toEqual([]);
  });
});
