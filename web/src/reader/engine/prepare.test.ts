import { describe, expect, it } from "vitest";
import { fontSizes, importsIn, LOOK_ID, prepare, prepareSheet, repair, sheetsIn } from "./prepare";

const AT = "http://books.test/api/reader/1/files/abc/OEBPS/Text/a%20b.xhtml";
const NONE = new Map<string, string>();

const parse = (xhtml: string) => {
  const doc = new DOMParser().parseFromString(xhtml, "application/xhtml+xml");
  expect(doc.getElementsByTagName("parsererror")).toHaveLength(0);
  return doc;
};
const page = (head: string, body = "<p>Hello</p>") =>
  `<?xml version="1.0"?>\n<html xmlns="http://www.w3.org/1999/xhtml"><head>${head}</head><body>${body}</body></html>`;

describe("prepare", () => {
  it("puts policy, address and look first in the head", () => {
    const doc = parse(prepare(page("<title>T</title>"), AT, NONE, "p > a{}"));
    const [policy, base, look, title] = [...doc.head.children];
    expect(policy.getAttribute("content")).toContain("script-src 'none'");
    expect(policy.getAttribute("content")).toMatch(/^default-src http:\/\/books\.test data: blob: 'unsafe-inline';/);
    expect(base.getAttribute("href")).toBe(AT);
    expect([look.id, look.textContent]).toEqual([LOOK_ID, "p > a{}"]);
    expect(title.textContent).toBe("T");
    expect(doc.body.textContent).toBe("Hello");
  });

  it("is not fooled about where the head is", () => {
    const heads = [
      `<!-- <html><head> -->${page("<script>1</script>").replace(/^<\?.*\?>\n/, "")}`,
      `\uFEFF<?xml version="1.0"?><!DOCTYPE html [<!ENTITY x "<head>">]><html xmlns="http://www.w3.org/1999/xhtml"><head><script>1</script></head><body/></html>`,
      `<html xmlns="http://www.w3.org/1999/xhtml" title="a > head"><!-- <head> --><head id='>'><script>1</script></head><body/></html>`,
    ];
    for (const text of heads) {
      const first = parse(prepare(text, AT, NONE, "")).head.firstElementChild!;
      expect(first.getAttribute("http-equiv")).toBe("Content-Security-Policy");
    }
  });

  it("works with an empty head and with none", () => {
    const empty = parse(prepare('<html xmlns="http://www.w3.org/1999/xhtml"><head/><body><p>x</p></body></html>', AT, NONE, ""));
    const none = parse(prepare('<html xmlns="http://www.w3.org/1999/xhtml"><body><p>x</p></body></html>', AT, NONE, ""));
    for (const doc of [empty, none]) {
      expect(doc.head.children).toHaveLength(3);
      expect(doc.body.textContent).toBe("x");
    }
  });

  it("puts in the style sheets at hand and leaves the others as links", () => {
    const text = page(
      `<link rel="stylesheet" href="../a.css" media="screen and (min-width: 1px)"/><link href='../b.css?x=1&amp;y=2' rel='stylesheet'></link>
       <!-- <link rel="stylesheet" href="../c.css"/> --><link rel="alternate stylesheet" href="../d.css"/><link rel="icon" href="i.png"/>`,
    );
    const [a, b] = ["http://books.test/api/reader/1/files/abc/OEBPS/a.css", "http://books.test/api/reader/1/files/abc/OEBPS/b.css?x=1&y=2"];
    expect(sheetsIn(text, AT)).toEqual([a, b]);
    const doc = parse(prepare(text, AT, new Map([[a, "a > b{content:']]>'}"]]), ""));
    const style = doc.querySelectorAll("style")[1];
    expect([style.getAttribute("media"), style.textContent]).toEqual(["screen and (min-width: 1px)", "a > b{content:']] >'}"]);
    expect([...doc.querySelectorAll("link")].map((l) => l.getAttribute("href"))).toEqual(["../b.css?x=1&y=2", "../d.css", "i.png"]);
  });

  it("drops the book's own base address and a page that sends itself away", () => {
    const doc = parse(prepare(page('<base href="http://x/"/><meta http-equiv="refresh" content="0;url=http://x/"/>'), AT, NONE, ""));
    expect(doc.querySelectorAll("base")).toHaveLength(1);
    expect(doc.querySelector('[http-equiv="refresh"]')).toBeNull();
  });
});

describe("repair", () => {
  it("makes well-formed XHTML of what only HTML readers can read", () => {
    const doc = parse(repair("<html><head><title/></head><body><p>Salt & pepper<br><a id='x'/><b>bold</p><p>after</body></html>"));
    expect([...doc.querySelectorAll("p")].map((p) => p.textContent)).toEqual(["Salt & pepperbold", "after"]);
    expect(doc.getElementById("x")!.textContent).toBe("");
  });
});

describe("style sheets", () => {
  it("get absolute addresses", () => {
    const css = prepareSheet(`@charset "x";@font-face{src:url( ../f/a%20b.ttf ) format("x"),url('data:font/x;base64,AA')} p{background:url("../i.png")}`, "http://h/css/m.css", NONE);
    expect(css.trim()).toBe(`@font-face{src:url("http://h/f/a%20b.ttf") format("x"),url('data:font/x;base64,AA')} p{background:url("http://h/i.png")}`);
  });

  it("get their imports put in, with the media they are for", () => {
    const css = `@import url("a.css");@import 'b.css' print; p{}`;
    expect(importsIn(css, "http://h/css/m.css")).toEqual(["http://h/css/a.css", "http://h/css/b.css"]);
    const whole = prepareSheet(css, "http://h/css/m.css", new Map([["http://h/css/a.css", "a{}"], ["http://h/css/b.css", "b{}"]]));
    expect(whole.split("\n").map((l) => l.trim())).toEqual(["a{}", "@media print{b{}}", "p{}"]);
  });

  it("get font sizes that follow the reader's size", () => {
    expect(fontSizes("p{font-size:12pt;x:1} b{font-size: 24px !important} i{font-size:small} u{font-size:1.2em} s{font-size:smaller;margin:12px}"))
      .toBe("p{font-size:1rem;x:1} b{font-size: 1.5rem !important} i{font-size:0.8125rem} u{font-size:1.2em} s{font-size:smaller;margin:12px}");
  });
});
