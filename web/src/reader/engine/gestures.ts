// What the reader does on the page: keys, taps, clicks, swipes, selecting.
// A frame keeps its events to itself, so they are read here and handed on.

export interface Handlers {
  key(e: KeyboardEvent): void;
  swipe(by: 1 | -1): void;
  /** A tap or click that is not on a link; in the frame's own pixels. */
  tap(x: number, y: number): void;
  link(a: Element): void;
  select(): void;
}

const SWIPE_PX = 40;
const SWIPE_MS = 800;
const TAP_PX = 10;
const TAP_MS = 500;
const SELECT_MS = 150;
/** A touch is followed by a made-up click; within this time it is that one. */
const CLICK_AFTER_TOUCH_MS = 700;

export function listen(doc: Document, on: Handlers): void {
  let down: { id: number; x: number; y: number; at: number; selected: boolean } | null = null;
  let lastTouch = -Infinity;
  const selected = () => !(doc.getSelection()?.isCollapsed ?? true);
  const linkAt = (n: EventTarget | null) => (n as Element | null)?.closest?.("a[href],a[*|href]") ?? null;
  const press = (target: EventTarget | null, x: number, y: number) => {
    const a = linkAt(target);
    if (a) on.link(a);
    else on.tap(x, y);
  };

  doc.addEventListener("keydown", (e) => on.key(e));

  doc.addEventListener("pointerdown", (e) => {
    // A second finger makes it a pinch.
    down = e.isPrimary ? { id: e.pointerId, x: e.clientX, y: e.clientY, at: e.timeStamp, selected: selected() } : null;
  });
  doc.addEventListener("pointercancel", () => (down = null));
  doc.addEventListener("pointerup", (e) => {
    if (e.pointerType === "mouse") return; // the click does it
    const d = down;
    down = null;
    lastTouch = e.timeStamp;
    // A touch while text is selected moves or ends the selection.
    if (!d || d.id !== e.pointerId || d.selected || selected()) return;
    const [dx, dy, ms] = [e.clientX - d.x, e.clientY - d.y, e.timeStamp - d.at];
    if (Math.abs(dx) < TAP_PX && Math.abs(dy) < TAP_PX) {
      if (ms < TAP_MS) press(e.target, e.clientX, e.clientY);
    } else if (Math.abs(dx) > SWIPE_PX && Math.abs(dx) > 1.5 * Math.abs(dy) && ms < SWIPE_MS) {
      on.swipe(dx < 0 ? 1 : -1);
    }
  });

  doc.addEventListener("click", (e) => {
    const a = linkAt(e.target);
    if (a) e.preventDefault(); // the frame itself never goes anywhere
    if (e.timeStamp - lastTouch < CLICK_AFTER_TOUCH_MS) return;
    const d = down;
    down = null;
    if (!d) {
      if (a && e.detail === 0) on.link(a); // Enter on a link
      return;
    }
    // A click that ends a selection or finishes one is no click on the page.
    if (d.selected || selected() || Math.abs(e.clientX - d.x) >= TAP_PX || Math.abs(e.clientY - d.y) >= TAP_PX) return;
    press(e.target, e.clientX, e.clientY);
  });
  doc.addEventListener("auxclick", (e) => linkAt(e.target) && e.preventDefault());
  doc.addEventListener("dragstart", (e) => e.preventDefault());

  let timer = 0;
  doc.addEventListener("selectionchange", () => {
    clearTimeout(timer);
    timer = window.setTimeout(on.select, SELECT_MS);
  });

  // The browser scrolls by itself to a selection or a focused link that is
  // on another page. The page moves only by turning.
  const back = () => {
    const root = doc.scrollingElement ?? doc.documentElement;
    for (const e of [root, doc.body]) {
      if (e.scrollLeft) e.scrollLeft = 0;
      if (e.scrollTop) e.scrollTop = 0;
    }
  };
  doc.addEventListener("scroll", back, true);
}
