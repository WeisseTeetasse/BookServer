// A made-up book and a small server for the page engine's tests
// (16-reader-engine.spec.ts). The engine is bundled from its source and put
// on an empty page, so these tests need neither the app nor its server, and
// can take the connection away.
import http from "node:http";
import type { AddressInfo } from "node:net";
import { fileURLToPath } from "node:url";
import { build } from "vite";

const HEAD = (title: string, more = "") =>
  `<head><title>${title}</title><link href="../Styles/main.css" rel="stylesheet" type="text/css"/>${more}</head>`;
const XHTML = 'xmlns="http://www.w3.org/1999/xhtml" xml:lang="en"';

/** A sentence whose words say where it is from, so that a test can recognise it. */
export const sentence = (chapter: string, p: number, s: number) =>
  `${chapter} ${p}.${s} ${"the lamp turned over the dark water and came back again ".repeat(1 + ((p * 7 + s * 3) % 3)).trim()}. `;

const span = (p: number, s: number, text: string) => `<span class="koboSpan" id="kobo.${p}.${s}">${text}</span>`;

const paragraphs = (chapter: string, from: number, to: number) =>
  Array.from({ length: to - from + 1 }, (_, i) => from + i)
    .map((p) => `<p>${[1, 2, 3].map((s) => span(p, s, sentence(chapter, p, s))).join("")}</p>`)
    .join("\n");

/** Fills more than two whole screens on every device. */
export const LONG = `Long ${"and the storm went on through the night ".repeat(260)}until morning.`;

const picture = (w: number, h: number, fill: string) =>
  `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}"><rect width="100%" height="100%" fill="${fill}"/></svg>`;

export const BIG_WORDS = "Umlauts äöü and \u{1F680} rockets fly.";

const files: Record<string, { type: string; body: string }> = {
  "OEBPS/Text/cover.xhtml": {
    type: "application/xhtml+xml",
    body: `<?xml version="1.0" encoding="utf-8"?><html ${XHTML}>${HEAD("Cover")}<body><div><img src="../Images/cover.svg" alt="Cover"/></div></body></html>`,
  },
  "OEBPS/kepubify-titlepage-dummy.xhtml": {
    type: "application/xhtml+xml",
    body: `<!DOCTYPE html><html ${XHTML}><head><title></title></head><body><p>Page intentionally left blank by kepubify.</p></body></html>`,
  },
  // The words "<head>" in a comment, a byte order mark, scripts, a picture
  // from elsewhere, and all kinds of links.
  "OEBPS/Text/one.xhtml": {
    type: "application/xhtml+xml",
    body: `\uFEFF<?xml version="1.0" encoding="iso-8859-1"?><!DOCTYPE html PUBLIC "-//W3C//DTD XHTML 1.1//EN" "http://www.w3.org/TR/xhtml11/DTD/xhtml11.dtd"><!-- <head> --><html ${XHTML}>
${HEAD("One", '<script type="text/javascript">parent.BAD = "inline"</script><script src="evil.js"></script>')}
<body onload="parent.BAD = 'onload'"><div id="book-columns"><div id="book-inner"><h1>${span(1, 1, "Chapter One")}</h1>
<p>${span(2, 1, "See ")}<a href="ch%20two.xhtml#note">${span(2, 2, "the note")}</a>${span(2, 3, " or ")}<a href="https://example.com/a?b=1">${span(2, 4, "the web")}</a>${span(2, 5, " or ")}<a href="#deep">${span(2, 6, "deeper")}</a>${span(2, 7, `. ${BIG_WORDS} `)}</p>
${paragraphs("One", 3, 40)}
<p class="fixed">${span(41, 1, "Fixed size and red. ")}</p>
<p>${span(42, 1, LONG)}</p>
${paragraphs("One", 43, 60)}
<a id="deep"></a><p>${span(61, 1, "Deep down here. ")}<a href="cover.xhtml">${span(61, 2, "Cover")}</a></p>
${paragraphs("One", 62, 80)}<img src="https://elsewhere.example/spy.png" alt=""/></div></div></body></html>`,
  },
  // Two paragraphs begin a new column each, so that one begins a new screen
  // also with two columns.
  "OEBPS/Text/ch two.xhtml": {
    type: "application/xhtml+xml",
    body: `<html ${XHTML}>${HEAD("Two")}<body>${paragraphs("Two", 1, 19)}${paragraphs("Two", 20, 21).replaceAll("<p>", '<p style="break-before:column">')}${paragraphs("Two", 22, 30)}<div id="note"></div>${paragraphs("Two", 31, 40)}</body></html>`,
  },
  // Its ending says nothing; one id twice, and notes that are not shown.
  "OEBPS/Text/three.xml": {
    type: "application/xhtml+xml",
    body: `<html ${XHTML}>${HEAD("Three", '<link href="../Styles/three.css" rel="stylesheet" type="text/css"/>')}<body>${paragraphs("Three", 1, 14)}<div style="display:none">${paragraphs("Hidden", 100, 130)}</div>
${paragraphs("Three", 15, 28).replaceAll(/id="kobo\.(1[5-9]|2\d)\./g, (_, p: string) => `id="kobo.${Number(p) - 14}.`)}</body></html>`,
  },
  "OEBPS/Text/plain.xhtml": {
    type: "application/xhtml+xml",
    body: `<html ${XHTML}>${HEAD("Plain")}<body>${Array.from({ length: 70 }, (_, i) => `<p>${sentence("Plain", i + 1, 1)}</p>`).join("")}</body></html>`,
  },
  "OEBPS/Text/pictures.xhtml": {
    type: "application/xhtml+xml",
    body: `<html ${XHTML}>${HEAD("Pictures")}<body>${paragraphs("Pic", 1, 4)}<p><img src="../Images/late.svg" alt=""/></p>${paragraphs("Pic", 5, 25)}</body></html>`,
  },
  "OEBPS/Text/drawn.xhtml": {
    type: "application/xhtml+xml",
    body: `<html ${XHTML}><head><title>Drawn</title></head><body><div><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="100%" height="100%" viewBox="0 0 400 600" preserveAspectRatio="none"><image width="400" height="600" xlink:href="../Images/late.svg"/></svg></div></body></html>`,
  },
  // Not well-formed: an open <br>, a bare ampersand, <a/>.
  "OEBPS/Text/broken.html": {
    type: "text/html",
    body: `<html><head><title/><link rel="stylesheet" href="../Styles/main.css"></head><body><a id="x"/><p>${span(1, 1, "Salt & pepper")}<br><b>${span(1, 2, "still here")}</p><script>parent.BAD="broken"</script></body></html>`,
  },
  "OEBPS/Styles/main.css": {
    type: "text/css",
    body: `@charset "utf-8"; @import url("more.css"); body { margin: 40px !important; width: 300px } p { margin: 0; line-height: 1.1; color: #000 } .fixed { font-size: 12pt; color: red } h1 { background: url(../Images/cover.svg) }`,
  },
  "OEBPS/Styles/more.css": { type: "text/css", body: "p { text-indent: 17px }" },
  // Only the third chapter uses it.
  "OEBPS/Styles/three.css": { type: "text/css", body: "p { text-indent: 23px }" },
  "OEBPS/Images/cover.svg": { type: "image/svg+xml", body: picture(1200, 3000, "#335577") },
  // Fills a page: once it is there, everything after it moves.
  "OEBPS/Images/late.svg": { type: "image/svg+xml", body: picture(600, 2400, "#775533") },
};

export const CHAPTERS = ["cover.xhtml", "one.xhtml", "ch two.xhtml", "three.xml", "plain.xhtml", "pictures.xhtml", "drawn.xhtml", "broken.html"]
  .map((f) => `OEBPS/Text/${f}`)
  .map((file) => ({ file, mediaType: files[file].type, size: Buffer.byteLength(files[file].body) }));

/** Every sentence that is to be seen, by chapter. */
export function sentencesOf(chapter: string, from: number, to: number): string[] {
  const out: string[] = [];
  for (let p = from; p <= to; p++) for (const s of [1, 2, 3]) out.push(sentence(chapter, p, s).trim());
  return out;
}

let bundle: Promise<string> | null = null;
/** The engine as one script (window.Reader). */
function engineScript(): Promise<string> {
  return (bundle ??= build({
    configFile: false,
    logLevel: "error",
    build: {
      write: false,
      lib: { entry: fileURLToPath(new URL("../src/reader/engine/index.ts", import.meta.url)), formats: ["iife"], name: "Reader" },
    },
  }).then((r) => (([r].flat()[0] as { output: { code: string }[] }).output[0].code)));
}

export interface BookServer {
  origin: string;
  /** Paths asked for so far. */
  asked: string[];
  /** Answers for a path take this long (ms); Infinity: until `delay` is cleared. */
  delay: Map<string, number>;
  /** Paths that answer 500. */
  failing: Set<string>;
  stop(): Promise<void>;
  /** On the same address again. */
  start(): Promise<void>;
}

export async function serveBook(): Promise<BookServer> {
  const script = (await engineScript()).replaceAll("</script", "<\\/script");
  const self: BookServer = { origin: "", asked: [], delay: new Map(), failing: new Set(), stop, start };
  let server: http.Server;
  let port = 0;

  async function start() {
    server = http.createServer(async (q, r) => {
      const path = decodeURIComponent(new URL(q.url!, "http://x").pathname);
      if (path === "/") {
        r.setHeader("content-type", "text/html");
        r.end(`<!doctype html><meta name="viewport" content="width=device-width"><style>html,body{margin:0;height:100%;overflow:hidden}#box{position:absolute;inset:0}</style><div id="box"></div><script>${script}</script>`);
        return;
      }
      const name = path.replace(/^\/book\//, "");
      self.asked.push(name);
      const wait = self.delay.get(name);
      if (wait) await new Promise((done) => setTimeout(done, wait));
      const f = files[name];
      r.writeHead(self.failing.has(name) ? 500 : f ? 200 : 404, { "content-type": f?.type ?? "text/plain", "cache-control": "no-store" });
      r.end(f && !self.failing.has(name) ? f.body : "");
    });
    await new Promise<void>((done) => server.listen(port, "127.0.0.1", done));
    port = (server.address() as AddressInfo).port;
    self.origin = `http://127.0.0.1:${port}`;
  }
  async function stop() {
    server.closeAllConnections();
    await new Promise((done) => server.close(done));
  }
  await start();
  return self;
}
