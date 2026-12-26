// Sizes and styles of a page: how wide the columns are for a box and a look,
// and the style sheet that makes a chapter's document follow them.
import type { Look } from "../types";

/** Room above and below the text, so that nothing is cut off at the edge. */
const EDGE = 8;

/** Page margins as a share of the box's width, by kind of box. */
const MARGINS = {
  two: { narrow: 0.045, normal: 0.062, wide: 0.09 },
  one: { narrow: 0.08, normal: 0.12, wide: 0.17 },
  phone: { narrow: 0.05, normal: 0.07, wide: 0.1 },
};
const PHONE = 700;
/**
 * The widest one page's line gets, in em of the text size: a single page in a
 * wide window stays a readable column in the middle instead of long lines.
 */
export const MEASURE = { narrow: 40, normal: 36, wide: 32 };

export interface Geometry {
  width: number;
  height: number;
  columns: 1 | 2;
  /** Left and right page margin. */
  pad: number;
  /** Between two columns: two margins, so that every screen looks the same. */
  gap: number;
  column: number;
  /** From one screen to the next. The box's width, or 1 px less when that is odd and has two columns. */
  step: number;
  /** The height the text can use. */
  text: number;
}

export function geometry(width: number, height: number, look: Pick<Look, "margin" | "columns" | "size">): Geometry {
  const columns = look.columns;
  const kind = columns === 2 ? "two" : width < PHONE ? "phone" : "one";
  let pad = Math.round(width * MARGINS[kind][look.margin]);
  if (kind === "one") pad = Math.max(pad, Math.round((width - MEASURE[look.margin] * look.size) / 2));
  const gap = 2 * pad;
  const column = Math.max(40, Math.floor((width - 2 * pad - (columns - 1) * gap) / columns));
  return { width, height, columns, pad, gap, column, step: columns * (column + gap), text: Math.max(40, height - 2 * EDGE) };
}

const SERIF = '"Iowan Old Style", "Charter", "Palatino Linotype", Georgia, serif';

/** Is this colour (#rgb, #rrggbb) a dark one? Anything else counts as light. */
export function isDark(color: string): boolean {
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(color.trim())?.[1];
  if (!hex) return false;
  const [r, g, b] = (hex.length === 3 ? [...hex].map((c) => c + c) : hex.match(/../g)!).map((c) => parseInt(c, 16));
  return 0.299 * r + 0.587 * g + 0.114 * b < 110;
}

/** Every declaration as !important: a book's own rules must not win here. */
const firm = (rules: Record<string, string>) =>
  Object.entries(rules).map(([k, v]) => `${k}:${v}!important`).join(";");

// Settings come from outside; they must not be able to end a rule.
const safe = (v: string) => v.replace(/[;{}<>\\]/g, "");

/**
 * The style sheet of a chapter: the page layout, and of the text only font,
 * size, line height, margins and colours. The :where() rules weigh nothing,
 * so they only fill in what the book leaves open.
 */
export function pageCss(g: Geometry, look: Look): string {
  const c = Object.fromEntries(Object.entries(look.colors).map(([k, v]) => [k, safe(v)])) as Look["colors"];
  const picture = Math.max(20, Math.floor(g.text - look.size * look.lineHeight * 0.5));
  const css = [
    `:where(body){font-family:${SERIF};text-align:justify;-webkit-hyphens:auto;hyphens:auto}`,
    `:where(h1,h2,h3,h4,h5,h6){line-height:1.25;-webkit-hyphens:none;hyphens:none;text-wrap:balance;break-after:avoid;break-inside:avoid}`,
    // :not(#_#_) matches everything and outweighs any selector of a book.
    `html:not(#_#_){${firm({
      margin: "0", padding: "0", border: "0", width: `${g.width}px`, height: `${g.height}px`,
      "min-height": "0", "max-width": "none", overflow: "hidden", background: c.page, "font-size": `${look.size}px`,
      "-webkit-text-size-adjust": "100%", "text-size-adjust": "100%", "overscroll-behavior": "none",
      "touch-action": "pinch-zoom", "-webkit-tap-highlight-color": "transparent",
    })}}`,
    `body:not(#_#_){${firm({
      display: "block", position: "static", float: "none", "box-sizing": "content-box", border: "0",
      margin: "0", padding: `${EDGE}px 0 ${EDGE}px ${g.pad}px`,
      width: `${g.columns * g.column + (g.columns - 1) * g.gap}px`, height: `${g.text}px`,
      "min-width": "0", "max-width": "none", "min-height": "0", "max-height": "none", overflow: "visible",
      "column-width": `${g.column}px`, "column-count": `${g.columns}`, "column-gap": `${g.gap}px`,
      "column-fill": "auto", "column-rule": "none",
      "font-size": "1rem", "line-height": `${look.lineHeight}`, color: c.ink, background: "transparent",
      "overflow-wrap": "break-word",
      // Always a layer of its own: making one at the first turn takes long in a big chapter.
      "will-change": "transform",
    })}}`,
    `body *{${firm({ color: "inherit", "background-color": "transparent" })}}`,
    `body a[href],body a[href] *{${firm({ color: c.accent })}}`,
    `a{-webkit-touch-callout:none}`,
    // Not on spans: a drop cap keeps its own line height.
    `body :is(p,div,section,article,blockquote,li,dt,dd,td,th,figcaption){${firm({ "line-height": "inherit" })}}`,
    `img,svg,video,canvas,object,embed{${firm({ "max-width": "100%", "max-height": `${picture}px`, "object-fit": "contain" })};break-inside:avoid}`,
    `pre{${firm({ "white-space": "pre-wrap" })}}`,
    `table{${firm({ "max-width": "100%" })}}`,
    `::selection{background:${c.selection}}`,
    `::highlight(bs-highlight){background-color:${c.highlight}}`,
    `::highlight(bs-note){background-color:${c.highlight};text-decoration:underline;text-decoration-color:${c.accent};text-decoration-thickness:2px}`,
    `::highlight(bs-hit){background-color:${c.hit}}`,
  ];
  if (look.font) {
    css.push(`body:not(#_#_),body :not(pre,pre *,code,code *,kbd,samp,tt){${firm({ "font-family": `${safe(look.font)},${SERIF}` })}}`);
  }
  if (isDark(look.colors.page)) {
    css.push(`body *{${firm({ "border-color": "currentColor" })}}`);
    // Black drawings on a see-through ground would vanish on a dark page.
    css.push(`img:is([src$=".png" i],[src$=".gif" i],[src$=".svg" i]){${firm({ "background-color": c.ink })}}`);
  }
  return css.join("\n");
}
