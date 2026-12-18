import { Link } from "react-router";
import { absoluteUrl } from "../../api/client";
import {
  useHighlightsWidget,
  useShuffleHighlight,
  whereLabel,
  type Highlight,
  type HighlightWidgetMode,
  type HighlightsWidget,
} from "../../api/highlights";
import { Icon } from "../../components/Icon";
import { defineWidget, maxOpt, type WidgetOpts, type WidgetProps } from "../types";
import { bookHref, MoreLink, WidgetEmpty, WidgetHeader, WidgetLoading, WidgetError } from "../shared";
import "./highlights.css";

// Highlights from the Kobo on the home board, in one of four modes chosen in
// the widget's settings. The server decides what to show (the day's quote,
// the newest, the current books' ones, the counts); this only draws it.

type Opts = { mode: HighlightWidgetMode; max?: number };

/** Quotes asked for when "max quotes" is empty: more than the largest widget shows. */
const AS_MANY_AS_FIT = 20;

const TITLES: Record<HighlightWidgetMode, string> = {
  quote: "Quote of the day",
  latest: "Latest highlights",
  reading: "From what you're reading",
  stats: "Highlights",
};

/** Text that already starts or ends with a quotation mark gets no extra ones. */
const OPEN = /^["“‘'«„]/;
const CLOSE = /["”’'»]$/;

function Cover({ h, className }: { h: Pick<Highlight, "bookId" | "coverVersion" | "coverColor" | "bookTitle">; className?: string }) {
  const url = h.coverVersion ? absoluteUrl(`/api/books/${h.bookId}/cover?v=${h.coverVersion}`) : undefined;
  return (
    <span className={`bc ${className ?? ""}`} style={{ background: h.coverColor || undefined }}>
      {url ? <img src={url} alt="" loading="lazy" decoding="async" draggable={false} /> : <span className="bc-none">{h.bookTitle}</span>}
    </span>
  );
}

function Quote({ text, className }: { text: string; className: string }) {
  return <blockquote className={`${className} ${OPEN.test(text) ? "own" : ""} ${CLOSE.test(text) ? "own-end" : ""}`}>{text}</blockquote>;
}

function QuoteOfTheDay({ data, arranging }: { data: HighlightsWidget; arranging: boolean }) {
  const shuffle = useShuffleHighlight();
  const h = shuffle.data ?? data.items[0];
  const tab = arranging ? -1 : 0;
  const where = whereLabel(h);
  return (
    <>
      <WidgetHeader icon="highlighter" title={shuffle.data ? "A highlight" : TITLES.quote}>
        {data.pool > 1 && (
          <button
            type="button"
            className="hw-next"
            tabIndex={tab}
            disabled={shuffle.isPending}
            onClick={() => shuffle.mutate(h.id)}
            title="Show another highlight (reloading brings back today's)"
          >
            <Icon name="shuffle" size={14} stroke={2.2} /> Another
          </button>
        )}
      </WidgetHeader>
      <figure className={`hw-day ${shuffle.isPending ? "stale" : ""}`} key={h.id}>
        <Link to="/highlights" className="hw-day-q" tabIndex={tab} title="All highlights">
          <Quote text={h.text} className="hw-big" />
          {h.note && (
            <p className="hw-note">
              <Icon name="highlighter" size={12} stroke={2} />
              {h.note}
            </p>
          )}
        </Link>
        <figcaption>
          <Link to={bookHref(h.bookId)} className="hw-src" tabIndex={tab}>
            <Cover h={h} className="hw-cv" />
            <span>
              <b>{h.bookTitle}</b>
              <small>
                {h.authors.join(", ")}
                {where && <span className="hw-where"> · {where}</span>}
              </small>
            </span>
          </Link>
          {h.starred && (
            <span className="hw-star" title="Starred">
              <Icon name="star" size={14} stroke={2} />
            </span>
          )}
        </figcaption>
      </figure>
    </>
  );
}

function List({ items, arranging }: { items: Highlight[]; arranging: boolean }) {
  return (
    <ul className="hw-list">
      {items.map((h) => (
        <li key={h.id}>
          <Link to={bookHref(h.bookId)} className="hw-row" tabIndex={arranging ? -1 : 0} title={h.bookTitle}>
            <Cover h={h} className="hw-thumb" />
            <span className="hw-row-t">
              <Quote text={h.text} className="hw-small" />
              <small>
                {h.starred && <Icon name="star" size={11} stroke={2.2} className="hw-star-s" />}
                <b>{h.bookTitle}</b>
                {whereLabel(h) && <> · {whereLabel(h)}</>}
              </small>
            </span>
          </Link>
        </li>
      ))}
    </ul>
  );
}

function Stats({ data, arranging }: { data: HighlightsWidget; arranging: boolean }) {
  const st = data.stats!;
  const n = (v: number) => v.toLocaleString();
  return (
    <div className="hw-stats">
      <div className="hw-figs">
        <div className="hw-fig main">
          <b>{n(st.thisYear)}</b>
          <small>in {st.year}</small>
        </div>
        <div className="hw-fig">
          <b>{n(st.allTime)}</b>
          <small>all time</small>
        </div>
        <div className="hw-fig">
          <b>{n(st.starred)}</b>
          <small>starred</small>
        </div>
        <div className="hw-fig">
          <b>{n(st.booksThisYear)}</b>
          <small>{st.booksThisYear === 1 ? "book" : "books"}</small>
        </div>
      </div>
      {st.topBook && (
        <Link to={bookHref(st.topBook.bookId)} className="hw-top" tabIndex={arranging ? -1 : 0}>
          <Cover h={{ ...st.topBook, bookTitle: st.topBook.title }} className="hw-cv" />
          <span>
            <small className="hw-top-l">Most highlighted</small>
            <b>{st.topBook.title}</b>
            <small>{st.topBook.authors.join(", ")}</small>
            <small className="hw-top-n">
              {n(st.topBook.count)} {st.topBook.count === 1 ? "highlight" : "highlights"}
            </small>
          </span>
        </Link>
      )}
    </div>
  );
}

function HighlightsWidgetView({ opts, arranging }: WidgetProps<Opts>) {
  const mode: HighlightWidgetMode = TITLES[opts.mode] ? opts.mode : "quote";
  const max = maxOpt(opts);
  const q = useHighlightsWidget(mode, Math.min(max || AS_MANY_AS_FIT, 20));
  const { data, isPending } = q;
  const live = data?.mode === mode ? data : undefined; // placeholder from another mode: wait

  if (q.isError && !live) {
    return (
      <>
        <WidgetHeader icon="highlighter" title={TITLES[mode]} />
        <WidgetError onRetry={q.refetch} />
      </>
    );
  }
  if (isPending || !live) {
    return (
      <>
        <WidgetHeader icon="highlighter" title={TITLES[mode]} />
        <WidgetLoading />
      </>
    );
  }
  if (live.pool === 0) {
    return (
      <>
        <WidgetHeader icon="highlighter" title={TITLES[mode]}>
          <MoreLink to="/highlights">All</MoreLink>
        </WidgetHeader>
        {mode === "reading" ? (
          <WidgetEmpty icon="highlighter" title="Nothing highlighted yet">
            Highlights you make in the book you're reading show up here.
          </WidgetEmpty>
        ) : (
          <WidgetEmpty icon="highlighter" title="No highlights yet">
            Highlight passages on your Kobo and they appear here after the next sync.
          </WidgetEmpty>
        )}
      </>
    );
  }
  if (mode === "quote") return <QuoteOfTheDay data={live} arranging={arranging} />;
  return (
    <>
      <WidgetHeader icon="highlighter" title={mode === "stats" ? `${TITLES.stats} in ${live.stats?.year ?? ""}` : TITLES[mode]}>
        <MoreLink to="/highlights">All</MoreLink>
      </WidgetHeader>
      {mode === "stats" ? <Stats data={live} arranging={arranging} /> : <List items={live.items} arranging={arranging} />}
    </>
  );
}

export default defineWidget<Opts>({
  type: "highlights", // stored in layouts: never rename
  name: "Highlights",
  desc: "A quote of the day from your highlights, the newest ones, or your highlight stats",
  icon: "highlighter",
  size: { w: 8, h: 4 },
  multi: true,
  max: { label: "Max quotes (latest, reading)" },
  defaults: { mode: "quote" },
  // Before widget widths the lists had their own count (3 or 5): it becomes "max quotes".
  upgrade: (o: WidgetOpts) => {
    const { count, ...rest } = o;
    return count !== undefined && rest.max === undefined ? { ...rest, max: Number(count) || undefined } : rest;
  },
  choices: [
    {
      key: "mode",
      label: "Show",
      choices: [
        { value: "quote", label: "Quote of the day" },
        { value: "latest", label: "Latest highlights" },
        { value: "reading", label: "From what you're reading" },
        { value: "stats", label: "Highlight stats" },
      ],
    },
  ],
  title: (o) => TITLES[o.mode] ?? "Highlights",
  Component: HighlightsWidgetView,
});
