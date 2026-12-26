// Keys, taps and swipes: what the reader means by them.

export type KeyAction = "next" | "prev" | "home" | "end" | "escape" | "fullscreen";

type Key = Pick<KeyboardEvent, "key" | "shiftKey" | "metaKey" | "ctrlKey" | "altKey" | "defaultPrevented" | "target">;

/** Elements that keep their own keys: typing in them must not turn pages. */
const TYPING = "input, textarea, select, [contenteditable='true']";

export function keyAction(e: Key): KeyAction | null {
  // Cmd+arrows, Cmd+F and the like belong to the browser.
  if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return null;
  const target = e.target as Element | null;
  // Escape still closes the panel the field is in.
  if (e.key !== "Escape" && target?.closest?.(TYPING)) return null;
  switch (e.key) {
    case "ArrowRight":
    case "PageDown":
      return "next";
    case "ArrowLeft":
    case "PageUp":
      return "prev";
    case " ":
      // On a button or link the space bar presses it.
      return target?.closest?.("button, a[href]") ? null : e.shiftKey ? "prev" : "next";
    case "Home":
      return "home";
    case "End":
      return "end";
    case "Escape":
      return "escape";
    case "f":
    case "F":
      return "fullscreen";
    default:
      return null;
  }
}

/**
 * Where a key moves the slider to, as a share of the book; null for other keys.
 * An arrow goes one percent, Page Up and Down ten, but at least to the next
 * `page` (the share of the book a page has), or a long page would hold it.
 */
export function slideTo(key: string, at: number, page: number): number | null {
  const by = { ArrowRight: 0.01, ArrowUp: 0.01, PageUp: 0.1, ArrowLeft: -0.01, ArrowDown: -0.01, PageDown: -0.1 }[key];
  const to = key === "Home" ? 0 : key === "End" ? 1 : by === undefined ? null : at + Math.sign(by) * Math.max(Math.abs(by), page) + 1e-6;
  return to === null ? null : Math.min(0.999999, Math.max(0, to));
}

/** A tap at the left or right quarter of the page turns it; in the middle it shows the bars. */
export function tapZone(x: number, width: number): "prev" | "next" | "middle" {
  return x < width * 0.25 ? "prev" : x > width * 0.75 ? "next" : "middle";
}

export interface Press { x: number; y: number; at: number }

/** A quick sideways stroke: 1 on to the next page, -1 back, null for anything else. */
export function swipeOf(from: Press, to: Press): 1 | -1 | null {
  const [dx, dy, ms] = [to.x - from.x, to.y - from.y, to.at - from.at];
  if (Math.abs(dx) <= 40 || Math.abs(dx) <= 1.5 * Math.abs(dy) || ms >= 800) return null;
  return dx < 0 ? 1 : -1;
}
