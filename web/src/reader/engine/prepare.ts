// Turns the text of a chapter file into a document the engine can open in a
// frame without the server: with its address, a policy that runs no scripts,
// and its style sheets inside. All of it works on text, before any parsing.

const ATTRS = `(?:[^>"']|"[^"]*"|'[^']*')*`;
// What may stand before <html> or <head>. Read piece by piece, so that a
// "<head>" inside a comment is not taken for the real one.
const COMMENT = `<!--[\\s\\S]*?-->`;
const GAP = `(?:\\s|${COMMENT}|<\\?[\\s\\S]*?\\?>)*`;
const DOCTYPE = `(?:<!DOCTYPE(?:[^>\\["']|"[^"]*"|'[^']*'|\\[[\\s\\S]*?\\])*>)?`;
const HEAD = new RegExp(`^(${GAP}${DOCTYPE}${GAP}<html\\b${ATTRS}>${GAP})<head\\b(${ATTRS})>`, "i");
const LINK = new RegExp(`${COMMENT}|<link\\b(${ATTRS})>(?:\\s*</link\\s*>)?`, "gi");

const unescape = (s: string) =>
  s.replace(/&(amp|quot|apos|lt|gt|#39|#38);/g, (_, e: string) => ({ amp: "&", quot: '"', apos: "'", lt: "<", gt: ">", "#39": "'", "#38": "&" })[e]!);
const escape = (s: string) => s.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");

function attribute(attrs: string, name: string): string | null {
  const m = new RegExp(`(?:^|\\s)${name}\\s*=\\s*(?:"([^"]*)"|'([^']*)')`, "i").exec(attrs);
  return m ? unescape(m[1] ?? m[2]) : null;
}

/** A style element whose content cannot end it, whatever the sheet says. */
const style = (css: string, attrs = "") => `<style${attrs}><![CDATA[${css.replace(/\]\]>/g, "]] >")}]]></style>`;

interface Sheet { url: string; media: string | null }

function sheetOf(attrs: string, address: string): Sheet | null {
  const rel = attribute(attrs, "rel")?.toLowerCase().split(/\s+/) ?? [];
  const href = attribute(attrs, "href");
  if (!href || !rel.includes("stylesheet") || rel.includes("alternate")) return null;
  try {
    return { url: new URL(href, address).href, media: attribute(attrs, "media") };
  } catch {
    return null;
  }
}

/** Splits a chapter at its head; null when the start is not plain XHTML. */
function split(text: string): { before: string; attrs: string; head: string; after: string } | null {
  const m = HEAD.exec(text);
  if (!m) return null;
  const from = m[0].length;
  if (m[2].trimEnd().endsWith("/")) return { before: m[1], attrs: m[2].replace(/\/\s*$/, ""), head: "", after: `</head>${text.slice(from)}` };
  const end = text.slice(from).search(/<\/head\s*>/i);
  if (end < 0) return null;
  return { before: m[1], attrs: m[2], head: text.slice(from, from + end), after: text.slice(from + end) };
}

/** The style sheets a chapter links to (absolute addresses). */
export function sheetsIn(text: string, address: string): string[] {
  const head = split(normal(text))?.head ?? "";
  return [...head.matchAll(LINK)].map((m) => (m[1] === undefined ? null : sheetOf(m[1], address)?.url)).filter((u): u is string => !!u);
}

/**
 * Makes well-formed XHTML with a head of anything a browser can read. Slow
 * (it parses the chapter an extra time), so only for files that need it.
 */
export function repair(text: string): string {
  let doc = new DOMParser().parseFromString(text, "application/xhtml+xml");
  if (doc.getElementsByTagName("parsererror").length || doc.documentElement.localName !== "html") {
    // HTML has no <title/> or <a/>: they would swallow what follows.
    const closed = text
      .replace(/^\uFEFF?\s*<\?xml[\s\S]*?\?>/, "")
      .replace(new RegExp(`<(title|script|style|a|i|b|em|strong|p|div|span|td|h[1-6])\\b(${ATTRS})/>`, "gi"), "<$1$2></$1>");
    doc = new DOMParser().parseFromString(closed, "text/html");
  }
  if (!doc.getElementsByTagName("head").length) {
    doc.documentElement.prepend(doc.createElementNS("http://www.w3.org/1999/xhtml", "head"));
  }
  const root = new XMLSerializer().serializeToString(doc.documentElement);
  return root.replace(/<head([^>]*)\/>/, "<head$1></head>");
}

// The text is already decoded, so what the file says about its encoding is
// dropped. A leading \uFEFF is no letter of the book.
const normal = (text: string) => text.replace(/^\uFEFF?\s*(<\?xml[\s\S]*?\?>)?/, "");

export const LOOK_ID = "bookserver-look";

/**
 * The document for a frame. `address` is where the chapter lives on the
 * server, `sheets` the style sheets that are at hand (by address), `look` the
 * engine's own style sheet. A sheet that is missing stays a link. `mend`: the
 * browser could not read it as it is.
 */
export function prepare(text: string, address: string, sheets: ReadonlyMap<string, string>, look: string, mend = false): string {
  const parts = (mend ? null : split(normal(text))) ?? split(repair(text));
  if (!parts) throw new Error("not a readable chapter");
  const origin = new URL(address).origin;
  const policy = [
    // Only this server: a book must not call home. No scripts, ever.
    `default-src ${origin} data: blob: 'unsafe-inline'`,
    "script-src 'none'", "object-src 'none'", "frame-src 'none'", "connect-src 'none'", "form-action 'none'",
  ].join("; ");
  const head = fontSizes(parts.head)
    .replace(LINK, (whole: string, attrs?: string) => {
      const sheet = attrs === undefined ? null : sheetOf(attrs, address);
      const css = sheet && sheets.get(sheet.url);
      if (css === null || css === undefined) return whole;
      return style(css, sheet!.media ? ` media="${escape(sheet!.media)}"` : "");
    })
    .replace(/<base\b/gi, "<meta") // ours is the one that counts
    .replace(/http-equiv\s*=\s*(["'])\s*refresh/gi, "name=$1refresh");
  return [
    parts.before, `<head${parts.attrs}>`,
    `<meta http-equiv="Content-Security-Policy" content="${escape(policy)}"/>`,
    `<base href="${escape(address)}"/>`,
    style(look, ` id="${LOOK_ID}"`),
    head, parts.after,
  ].join("");
}

const KEYWORDS: Record<string, number> = {
  "xx-small": 0.5625, "x-small": 0.625, small: 0.8125, medium: 1, large: 1.125, "x-large": 1.5, "xx-large": 2,
};

/** Fixed font sizes as shares of the reader's own size, so that it reaches them. */
export function fontSizes(css: string): string {
  return css.replace(
    /(font-size\s*:\s*)(?:(\d*\.?\d+)(px|pt)|((?:xx?-)?(?:small|large)|medium))(?=\s*(?:[;}!"'\n]|$))/gi,
    (_, name: string, n?: string, unit?: string, word?: string) => {
      const rem = word ? KEYWORDS[word.toLowerCase()] : (Number(n) * (unit!.toLowerCase() === "pt" ? 4 / 3 : 1)) / 16;
      return `${name}${+rem.toFixed(4)}rem`;
    },
  );
}

const IMPORT = /@import\s+(?:url\(\s*)?(?:"([^"]*)"|'([^']*)'|([^\s"');]+))\s*\)?\s*([^;]*);/gi;
const CSS_URL = /url\(\s*(?:"([^"]*)"|'([^']*)'|([^"')\s]*))\s*\)/gi;

const absolute = (href: string, address: string) => {
  try {
    return new URL(href, address).href;
  } catch {
    return href;
  }
};

/** The style sheets another one brings in, in order. */
export function importsIn(css: string, address: string): string[] {
  return [...css.matchAll(IMPORT)].map((m) => absolute(m[1] ?? m[2] ?? m[3], address));
}

/**
 * A style sheet that works from anywhere: addresses made absolute, imported
 * sheets (`imported`, by address) put in, font sizes made relative.
 */
export function prepareSheet(css: string, address: string, imported: ReadonlyMap<string, string>): string {
  const whole: string[] = [];
  const rest = css
    .replace(/^\uFEFF?\s*@charset[^;]*;/i, "")
    .replace(IMPORT, (_, a?: string, b?: string, c?: string, media?: string) => {
      const inner = imported.get(absolute(a ?? b ?? c ?? "", address)) ?? "";
      whole.push(media?.trim() ? `@media ${media.trim()}{${inner}}` : inner);
      return "";
    })
    .replace(CSS_URL, (m, a?: string, b?: string, c?: string) => {
      const href = a ?? b ?? c ?? "";
      return !href || /^(data:|#)/i.test(href) ? m : `url("${absolute(href, address).replace(/"/g, "%22")}")`;
    });
  return [...whole, fontSizes(rest)].join("\n");
}
