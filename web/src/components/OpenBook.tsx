// "Open book": the way into the web reader, on the book page and on Home. An
// ordinary link in a window of its own, so the page behind it stays as it is.
// Opened from the Home Screen there are no windows: a new one would come up as
// a Safari sheet with its address bar, so the reader takes the app's place.
import type { CSSProperties } from "react";
import { Link } from "react-router";
import { Icon } from "./Icon";
import "./openbook.css";

export function OpenBook({ id, tint, className = "" }: { id: number; tint?: string; className?: string }) {
  const own = homeScreenApp() ? {} : { target: "_blank", rel: "noopener" };
  return (
    <Link className={`openbook ${className}`} style={tint ? ({ "--tint": tint } as CSSProperties) : undefined} to={`/read/${id}`} {...own}>
      <Icon name="open" size={17} />
      Open book
    </Link>
  );
}

/** Started from the Home Screen (iPhone, iPad), without Safari's bars around it. */
export function homeScreenApp(): boolean {
  return (navigator as Navigator & { standalone?: boolean }).standalone === true || !!window.matchMedia?.("(display-mode: standalone)").matches;
}

/** The narrowest the button gets: its icon and words with room at both sides. */
export const OPEN_MIN = 140;

/**
 * Width of the button under the author on a phone, so that it ends where the
 * author line ends. An author line too short for the button hands over to the
 * title; when that is too short as well, the button keeps its smallest size.
 */
export function openWidth(author: number, title: number): number {
  return author >= OPEN_MIN ? author : Math.max(title, OPEN_MIN);
}

/** How far the text of an element reaches from its left edge: its longest line, not its box. */
export function textWidth(el: Element): number {
  const text = document.createRange();
  text.selectNodeContents(el);
  const left = el.getBoundingClientRect().left;
  return Math.ceil(Math.max(0, ...Array.from(text.getClientRects(), (r) => r.right - left)));
}
