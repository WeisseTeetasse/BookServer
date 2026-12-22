// The author page sorted by series: the books of a series stand together
// under its name, and a line under the covers joins them in reading order,
// with a circle per book (its number, or a check once read or given up). Series share a
// row when they fit; the line of a series too long for one row runs off the
// page's edge and goes on in the next row.
import { memo, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { Link } from "react-router";
import type { BookSummary } from "../api/client";
import { useBookWindow, type BookFilter } from "../api/library";
import { Icon } from "./icons";
import { authorsText, Cover, Empty, LoadFailed, fmtIndex, statusLabel } from "./parts";
import { groupBySeries, packRows, pathSize, runWidth, seriesColor, type PathSize, type Run } from "./pathLayout";
import { VirtualGrid } from "./VirtualGrid";
import "./path.css";

const GAP_Y = 44;
/** What a row holds besides its covers: path and captions (the heading comes on top). */
const BELOW_COVER = 88;
/** Every book of the author: a group can only be laid out whole. */
const ALL: [number, number] = [0, Number.MAX_SAFE_INTEGER];

// The width the view had last, so Back lays it out at its real height at once
// and the router can put the page back where it was (see VirtualGrid).
let lastWidth = 0;

/** About how wide a series name is in the heading's type. */
const nameWidth = (name: string) => name.length * 12;
const COUNT_WIDTH = 60;

export function SeriesPath({ filter }: { filter: BookFilter }) {
  const win = useBookWindow(filter, ALL);
  const ref = useRef<HTMLDivElement>(null);
  const [measured, setMeasured] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const set = (w: number) => {
      if (w > 0) setMeasured((lastWidth = w));
    };
    set(el.clientWidth);
    const ro = new ResizeObserver(([e]) => e && set(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const width = measured || lastWidth || window.innerWidth;

  // The books up to the first page that is not there yet.
  const { total, at } = win;
  const books = useMemo(() => {
    const out: BookSummary[] = [];
    for (let i = 0; i < total; i++) {
      const b = at(i);
      if (!b) break;
      out.push(b);
    }
    return out;
  }, [total, at]);
  const size = useMemo(() => pathSize(width), [width]);
  const groups = useMemo(() => groupBySeries(books), [books]);
  const rows = useMemo(() => packRows(groups, width, size), [groups, width, size]);
  // A long name over a single cover needs a second line. All rows are equally
  // tall, so either every heading has room for one or none does.
  const tall = groups.some((g) => nameWidth(g.name) > runWidth(Math.min(g.books.length, size.cols), size));
  const failed = books.length < total && win.failedAt(books.length);

  return (
    <div ref={ref} className={`spath ${tall ? "tall" : ""}`}>
      {win.failed ? (
        <LoadFailed what="These books" error={win.error} retry={win.retry} />
      ) : !win.isPending && total === 0 ? (
        <Empty icon="search" title="Nothing here" />
      ) : (
        <VirtualGrid
          kind={`series-path${tall ? "-tall" : ""}`}
          count={rows.length}
          minTile={(w) => Math.max(w, 1)}
          gapX={size.groupGap}
          gapY={GAP_Y}
          estimate={() => size.tile * 1.5 + BELOW_COVER + (tall ? 64 : 38)}
          className={win.isPlaceholder ? "stale" : ""}
          resetKey={JSON.stringify(filter)}
          itemKey={(i) => `${rows[i][0].group.id}-${rows[i][0].books[0].id}`}
          renderItem={(i) => <PathRow row={rows[i]} size={size} width={width} />}
        />
      )}
      {failed && (
        <div className="spath-err" role="alert">
          <span>Couldn’t load the rest of these books</span>
          <button type="button" className="btn-soft" onClick={win.retry}>
            Try again
          </button>
        </div>
      )}
    </div>
  );
}

function PathRow({ row, size, width }: { row: Run[]; size: PathSize; width: number }) {
  return (
    <div className="spath-row" style={{ gap: size.groupGap }}>
      {row.map((run) => (
        <PathRun key={run.group.id ?? "none"} run={run} size={size} width={width} />
      ))}
    </div>
  );
}

function PathRun({ run, size, width }: { run: Run; size: PathSize; width: number }) {
  const { group, books, start, end } = run;
  const w = runWidth(books.length, size);
  const cls = ["spath-run", group.id === null && "alone", !start && "from-before", !end && "goes-on", books.length === 1 && "single"].filter(Boolean).join(" ");
  const style = {
    width: w,
    ["--c"]: seriesColor(group.id),
    ["--gap"]: `${size.gap}px`,
    ["--rest"]: `${Math.max(0, width - w)}px`, // from the last cover to the page's edge
  } as CSSProperties;
  // The name comes first: the count only shows where both fit on a line.
  const count = group.books.length > 1 && nameWidth(group.name) + COUNT_WIDTH <= w;
  return (
    <section className={cls} style={style} aria-label={start ? group.name : `${group.name}, continued`}>
      <header>
        <h2 title={group.name}>{group.id === null ? group.name : <Link to={`/series/${group.id}`}>{group.name}</Link>}</h2>
        {start && count && <small>{group.books.length} books</small>}
      </header>
      <div className="spath-books" style={{ gridTemplateColumns: `repeat(${books.length}, ${size.tile}px)`, columnGap: size.gap }}>
        {books.map((b) => (
          <PathTile key={b.id} book={b} />
        ))}
      </div>
    </section>
  );
}

/** One book on the path: cover, its circle on the line, title. */
const PathTile = memo(function PathTile({ book }: { book: BookSummary }) {
  const index = book.series?.index;
  const place = !book.series ? "Novel" : index != null ? `Book ${fmtIndex(index)}` : "";
  const state = book.status === "want" ? "" : statusLabel(book.status);
  const done = book.status === "read" || book.status === "dnf"; // behind you, finished or not
  return (
    <Link className="tile" to={`/books/${book.id}`} title={`${book.title}, ${authorsText(book)}`}>
      <span className="tile-cv">
        <Cover url={book.coverUrl} color={book.coverColor} title={book.title} />
        {book.status === "dnf" && <span className="flag">{statusLabel("dnf")}</span>}
        {book.status === "reading" && (
          <span className="pg" title={`${Math.round((book.progress ?? 0) * 100)} %`}>
            <i style={{ transform: `scaleX(${book.progress ?? 0})` }} />
          </span>
        )}
      </span>
      <span className="spath-mark" aria-hidden="true">
        <span className={`spath-dot ${done ? "done" : ""}`}>
          {done ? <Icon name="check" size={13} stroke={3} /> : index != null ? fmtIndex(index) : <i />}
        </span>
      </span>
      <b>{book.title}</b>
      <small className={state && "on"}>{[place, state].filter(Boolean).join(" · ") || "\u00a0"}</small>
    </Link>
  );
});
