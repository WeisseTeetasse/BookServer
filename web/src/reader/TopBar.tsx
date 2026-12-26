// The bar at the top: close, contents, title, search, highlights, text settings.
import { type Panel, useReader } from "./context";
import { ReaderIcon } from "./icons";
import { useView } from "./view";

export function TopBar() {
  const { panel, openPanel } = useReader();
  const { book, current, barsShown, close, fullscreen } = useView();
  const chapter = book.contents[current]?.title;
  const button = (p: Panel) => ({
    type: "button" as const,
    className: "reader-ib",
    "aria-pressed": panel === p,
    onClick: () => openPanel(panel === p ? null : p),
  });
  return (
    <header className="reader-bar reader-glass reader-top" data-reader-ui inert={!barsShown}>
      <button type="button" className="reader-ib" aria-label="Close the reader" onClick={close}>
        <ReaderIcon name="x" />
      </button>
      <button {...button("contents")} aria-label="Contents">
        <ReaderIcon name="list" />
        <span className="reader-wide">Contents</span>
      </button>
      <div className="reader-ttl">
        <b>{book.title}</b>
        {chapter && <span>&nbsp;·&nbsp; {chapter}</span>}
      </div>
      <button {...button("search")} aria-label="Search">
        <ReaderIcon name="search" />
      </button>
      <button {...button("highlights")} aria-label="Highlights">
        <ReaderIcon name="pen" />
      </button>
      {fullscreen.can && (
        <button
          type="button"
          className="reader-ib"
          aria-label={fullscreen.on ? "Leave fullscreen" : "Fullscreen"}
          title={fullscreen.on ? "Leave fullscreen (F)" : "Fullscreen (F)"}
          onClick={fullscreen.toggle}
        >
          <ReaderIcon name={fullscreen.on ? "shrink" : "expand"} />
        </button>
      )}
      <button {...button("settings")} aria-label="Text and page">
        <span className="reader-aa">
          <small>A</small>A
        </span>
      </button>
    </header>
  );
}
