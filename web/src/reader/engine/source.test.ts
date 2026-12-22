import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { type Book, BookSource, Missing } from "./source";

let files: Record<string, string>;
let asked: string[];
let offline: boolean;
let sources: BookSource[];

beforeEach(() => {
  vi.useFakeTimers();
  asked = [];
  offline = false;
  sources = [];
  files = {};
  vi.stubGlobal("fetch", async (url: string) => {
    const name = new URL(url).pathname.slice(1);
    asked.push(name);
    if (offline) throw new TypeError("Load failed");
    return name in files ? new Response(files[name]) : new Response("", { status: 404 });
  });
});
afterEach(() => sources.forEach((s) => s.destroy()));

const chapter = (body: string, head = "") => `<html xmlns="http://www.w3.org/1999/xhtml"><head>${head}</head><body>${body}</body></html>`;

/** A book of chapters "0", "1", … of `size` letters each. */
function make(n: number, size: number, limit?: number): BookSource {
  const names = Array.from({ length: n }, (_, i) => `${i}`);
  for (const f of names) files[f] = chapter("").replace("<body>", `<body>${"x".repeat(size - chapter("").length)}`);
  const book: Book = { chapters: names.map((file) => ({ file, mediaType: "application/xhtml+xml", size })), url: (f) => `/${f}` };
  const s = new BookSource(book, limit);
  sources.push(s);
  return s;
}
const kept = (s: BookSource, n: number) => Array.from({ length: n }, (_, i) => i).filter((i) => s.has(i));

describe("keeping the book", () => {
  it("fetches onward first, then what came before, each once", async () => {
    const s = make(6, 200);
    await s.document(2, "");
    await s.keepAround(2);
    expect(asked).toEqual(["2", "3", "4", "5", "1", "0"]);
    await s.keepAround(4);
    await s.document(0, "");
    expect(asked).toHaveLength(6);
  });

  it("stays below its limit, and makes room for what is nearer", async () => {
    const s = make(8, 200, 700);
    await s.keepAround(0);
    expect(kept(s, 8)).toEqual([0, 1, 2]);
    await s.keepAround(4);
    expect(kept(s, 8)).toEqual([4, 5, 6]);
    // A chapter bigger than the room left is shown all the same.
    expect(await s.document(1, "")).toContain("xxx");
    expect(kept(s, 8)).toHaveLength(3);
  });

  it("waits while there is no connection, longer each time, and goes on when it is back", async () => {
    const s = make(3, 200);
    offline = true;
    const done = s.keepAround(0);
    await vi.advanceTimersByTimeAsync(2_000 + 4_000 + 8_000 + 10);
    expect(asked).toEqual(["0", "0", "0", "0"]);
    offline = false;
    window.dispatchEvent(new Event("online"));
    await vi.advanceTimersByTimeAsync(10);
    await done;
    expect(kept(s, 3)).toEqual([0, 1, 2]);
  });

  it("does not ask again and again for a chapter the server does not have", async () => {
    const s = make(3, 200);
    delete files["1"];
    await s.keepAround(0);
    expect(asked).toEqual(["0", "1", "2"]);
    await expect(s.document(1, "")).rejects.toBeInstanceOf(Missing);
  });

  it("stops when the reader is closed", async () => {
    const s = make(3, 200);
    offline = true;
    const done = s.keepAround(0);
    await vi.advanceTimersByTimeAsync(10);
    s.destroy();
    await done;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(asked).toEqual(["0"]);
  });
});

describe("style sheets", () => {
  const link = '<link rel="stylesheet" href="a.css"/>';

  it("are fetched once for the whole book, with those they bring in", async () => {
    const s = make(2, 200);
    files["0"] = files["1"] = chapter("x", link);
    files["a.css"] = '@import "b.css"; p{color:red}';
    files["b.css"] = "i{color:blue}";
    const html = await s.document(0, "");
    expect(html).toContain("i{color:blue}");
    expect(html).toContain("p{color:red}");
    await s.document(1, "");
    expect(asked).toEqual(["0", "a.css", "b.css", "1"]);
  });

  it("that bring each other in come to an end", async () => {
    const s = make(1, 200);
    files["0"] = chapter("x", `${link}<link rel="stylesheet" href="b.css"/>`);
    files["a.css"] = '@import "b.css"; p{color:red}';
    files["b.css"] = '@import "a.css"; i{color:blue}';
    const html = await s.document(0, "");
    expect(html).toContain("p{color:red}");
    expect(html).toContain("i{color:blue}");
  });

  it("missing for lack of a connection are asked for again, others not", async () => {
    const s = make(2, 200);
    files["0"] = chapter("x", link);
    files["a.css"] = "p{color:red}";
    const real = fetch;
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.endsWith(".css")) throw new TypeError("Load failed");
      return real(url);
    });
    expect(await s.document(0, "")).toContain('href="a.css"');
    vi.stubGlobal("fetch", real);
    expect(await s.document(0, "")).toContain("p{color:red}");
    files["1"] = chapter("x", '<link rel="stylesheet" href="none.css"/>');
    await s.document(1, "");
    await s.document(1, "");
    expect(asked.filter((a) => a === "none.css")).toHaveLength(1);
  });
});
