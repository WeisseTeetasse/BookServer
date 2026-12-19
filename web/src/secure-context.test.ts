// The server is opened over plain http on the home network (not HTTPS, not
// localhost), so the page is not a "secure context". APIs that browsers only
// offer there are undefined, and code that calls them breaks silently: every
// upload once failed because of crypto.randomUUID. Keep them out of the UI.
import { describe, expect, it } from "vitest";

const SECURE_ONLY = [/crypto\.randomUUID/, /crypto\.subtle/, /navigator\.serviceWorker/, /navigator\.clipboard/];
/** The one place allowed to use the clipboard API, with a fallback for http. */
const ALLOWED = new Set(["components/clipboard.ts"]);

/** Every UI source file (no tests, no type declarations), by path below src. */
const sources = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.*", "!./**/*.d.ts"], {
  query: "?raw",
  import: "default",
  eager: true,
});

describe("secure-context-only APIs", () => {
  it("are not used by the UI", () => {
    const files = Object.entries(sources).map(([p, text]) => [p.slice(2), text] as const);
    expect(files.length).toBeGreaterThan(50);
    const hits = files
      .filter(([f]) => !ALLOWED.has(f))
      .flatMap(([f, text]) => SECURE_ONLY.filter((r) => r.test(text)).map((r) => `${f}: ${r.source}`));
    expect(hits).toEqual([]);
  });
});
