// The bar at the bottom: the page in the chapter, a slider through the book
// and how far that is.
import { useRef } from "react";
import { slideTo } from "./input";
import { PHONE } from "./settings";
import { useView } from "./view";

/** With more chapter files than this, the slider is drawn in one piece. */
const PIECES = 40;

export function BottomBar() {
  const { book, page, width, percent, minutes, seek, home, barsShown, settings } = useView();
  const slider = useRef<HTMLDivElement>(null);
  if (!page) return null;
  const phone = width <= PHONE;
  const columns = width > 1000 ? 2 : 1;
  const first = (page.page - 1) * columns + 1;
  const last = page.page * columns;
  const pages = page.pages * columns;
  const where = columns === 2 ? `Pages ${first}–${last} of ${pages}` : `Page ${first} of ${pages}`;
  const at = (percent ?? 0) / 100;
  const pieces = book.chapters.length <= PIECES ? book.chapters : [{ file: "book", start: 0, share: 1 }];
  const left = minutes === 0 ? "end of chapter" : `${minutes} min left${phone ? "" : " in chapter"}`;
  return (
    <footer className="reader-bar reader-glass reader-bottom" data-reader-ui inert={!barsShown} data-window={settings.window}>
      <span className="reader-t">{phone ? where : `${where} in this chapter`}</span>
      <div
        className="reader-slider"
        role="slider"
        aria-label="Place in the book"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent ?? 0}
        tabIndex={0}
        ref={slider}
        onKeyDown={(e) => {
          const c = book.chapters.find((c) => c.file === page.file);
          if (!c || e.metaKey || e.ctrlKey || e.altKey) return;
          const share = c.share / page.pages;
          const to = slideTo(e.key, c.start + share * (page.page - 1), share);
          if (to === null) return;
          e.preventDefault(); // or the window turns the page
          seek(to);
        }}
        onClick={(e) => {
          const r = slider.current!.getBoundingClientRect();
          if (r.width) seek(Math.min(0.999999, Math.max(0, (e.clientX - r.left) / r.width)));
        }}
      >
        {pieces.map((c) => (
          <i key={c.file} style={{ left: `calc(${c.start * 100}% + 1px)`, width: `max(0px, calc(${c.share * 100}% - 3px))` }}>
            <b style={{ width: `${Math.min(1, Math.max(0, (at - c.start) / (c.share || 1))) * 100}%` }} />
          </i>
        ))}
        {home !== null && <em style={{ left: `${home * 100}%` }} />}
        <u style={{ left: `${at * 100}%` }} />
      </div>
      <span className="reader-t">{percent === null ? "" : `${percent} %  ·  ${left}`}</span>
    </footer>
  );
}
