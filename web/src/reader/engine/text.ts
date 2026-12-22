// Between the page's text and the sentence ids of the KEPUB: a place is a
// sentence span and an offset in its text (UTF-16 units, as on the Kobo).
import type { Spot, TextRange } from "../types";

export const SENTENCE = "koboSpan";

const XHTML_TEXT = 4; // NodeFilter.SHOW_TEXT

/** The text node and offset of a character in an element (or text node). */
function point(node: Node, char: number, side: "start" | "end"): [Node, number] {
  const walker = node.ownerDocument!.createTreeWalker(node, XHTML_TEXT);
  let left = char;
  let last: [Node, number] = [node, 0];
  for (let t = node.nodeType === 3 ? node : walker.nextNode(); t; t = walker.nextNode()) {
    const n = (t as Text).data.length;
    // A start belongs to the letter after it, an end to the one before.
    if (side === "start" ? left < n : left <= n) return [t, left];
    left -= n;
    last = [t, n];
  }
  return last;
}

/** The range from one character of a node to another one. */
export function charRange(node: Node, from: number, to: number): Range {
  const r = node.ownerDocument!.createRange();
  r.setStart(...point(node, from, "start"));
  r.setEnd(...point(node, to, "end"));
  return r;
}

/** Where a text range is in this document; null if it is not there. */
export function toRange(doc: Document, t: Pick<TextRange, "start" | "end">): Range | null {
  const a = doc.getElementById(t.start.span);
  const b = doc.getElementById(t.end.span);
  if (!a || !b) return null;
  const r = doc.createRange();
  r.setStart(...point(a, t.start.char, "start"));
  const [node, at] = point(b, t.end.char, "end");
  // setEnd before the start would silently move the start.
  if (r.comparePoint(node, at) < 0) return null;
  r.setEnd(node, at);
  return r.collapsed ? null : r;
}

/** First index for which `is` holds (`is` must go from false to true once). */
export function firstWhere(n: number, is: (i: number) => boolean): number {
  let lo = 0;
  let hi = n;
  while (lo < hi) {
    const m = (lo + hi) >> 1;
    if (is(m)) hi = m;
    else lo = m + 1;
  }
  return lo;
}

/**
 * The sentences and offsets of a range, without the blanks at its ends; null
 * if it holds no text of any sentence. Its ends may lie anywhere, also
 * between two paragraphs.
 */
export function toSpots(r: Range, spans: readonly Element[]): { start: Spot; end: Spot } | null {
  const doc = r.startContainer.ownerDocument ?? (r.startContainer as Document);
  const chars = (span: Element, node: Node, at: number) => {
    const before = doc.createRange();
    before.setStart(span, 0);
    before.setEnd(node, at);
    return before.toString().length;
  };
  let i = firstWhere(spans.length, (k) => r.comparePoint(spans[k], spans[k].childNodes.length) >= 0);
  let j = firstWhere(spans.length, (k) => r.comparePoint(spans[k], 0) > 0) - 1;
  if (i > j) return null;
  let from = r.comparePoint(spans[i], 0) >= 0 ? 0 : chars(spans[i], r.startContainer, r.startOffset);
  let to = r.comparePoint(spans[j], spans[j].childNodes.length) <= 0
    ? spans[j].textContent!.length
    : chars(spans[j], r.endContainer, r.endOffset);

  for (;;) {
    const text = spans[i].textContent!;
    while (from < text.length && /\s/.test(text[from])) from++;
    if (from < text.length || i === j) break;
    i++;
    from = 0;
  }
  for (;;) {
    const text = spans[j].textContent!;
    while (to > 0 && /\s/.test(text[to - 1])) to--;
    if (to > 0 || i === j) break;
    j--;
    to = spans[j].textContent!.length;
  }
  if (i === j && from >= to) return null;
  return { start: { span: spans[i].id, char: from }, end: { span: spans[j].id, char: to } };
}
