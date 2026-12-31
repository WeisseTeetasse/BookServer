import { DeleteBooks } from "./DeleteBooks";
// /books/:id, the "Quote" design (owner, 2026-12-18): a banner washed in the
// cover's colours that fades out downward, the reading figures standing in
// the fade, the series row and more by the author on the page below, the
// owner's Hardcover review beside the series for a Read book, highlights when
// there are any, and a slim bar once the banner has scrolled away.
// Every figure comes from the server (GET /books/{id}/stats and /related);
// this page only formats it. Progress is shown only: it comes from the Kobo.
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { absoluteUrl, type Book } from "../api/client";
import { fmtDay, fmtMinutes, fmtPace, useBookRelated, useBookStats, type BookRelated, type BookStats, type RelatedGroup } from "../api/bookpage";
import { useBookHighlights, whereLabel } from "../api/highlights";
import { useSetListened } from "../api/stats";
import { useBook, useUpdateReading, type ReadingStatus } from "../api/library";
import { missing, reason, useShownHere } from "../api/queryClient";
import { useBookShelves } from "../api/shelves";
import { useBookUpNext, useSetUpNext } from "../api/upnext";
import { MetadataSourceNote } from "../review/MetadataSettings";
import { EditBook } from "./EditBook";
import { CARD_QUOTES, LookBack } from "./LookBack";
import { ChangeMatch } from "./ChangeMatch";
import { OpenBook, openWidth, textWidth } from "../components/OpenBook";
import { Icon } from "./icons";
import { Popover } from "./overlay";
import { RatingStars, Star } from "./RatingStars";
import { Cover, Missing, STATUS, fmtIndex, languageName, statusLabel, tintOf } from "./parts";
import { BookTextSearch } from "../search/BookTextSearch";
import "./library.css";
import "./bookpage.css";

export function BookPage() {
  const id = Number(useParams().bookId);
  // One fresh view per book: moving from one book to another (series row, more
  // by the author) must not carry over what was opened on the last one, such
  // as a revealed spoiler, an expanded review or description, or open menus.
  return <BookView key={id} id={id} />;
}

function BookView({ id }: { id: number }) {
  const q = useBook(id);
  const b = q.data;
  const statsQ = useBookStats(id);
  const stats = statsQ.data;
  const highlights = useBookHighlights(id);
  const related = useBookRelated(id).data;
  const sentinel = useRef<HTMLDivElement>(null);
  const slim = useSlim(sentinel);
  // Search inside the book only when the global search sent us here with ?find=.
  const fromSearch = useSearchParams()[0].has("find");

  useEffect(() => {
    window.scrollTo(0, 0);
  }, []);

  if (missing(q)) {
    return (
      <div className="lib">
        <Missing q={q} what="This book" icon="book" title="This book is not in the library">
          <Link className="lnk" to="/library">
            Back to the library
          </Link>
        </Missing>
      </div>
    );
  }
  if (!b) return <div className="bp bp-loading" />;

  const style = {
    "--tint": tintOf(b),
    "--img": b.coverUrl ? `url("${absoluteUrl(b.coverUrl)}")` : "none",
    "--wo": b.status === "want" ? 0.5 : 0.7,
  } as CSSProperties;
  const series = related?.series;
  const review = b.status === "read" ? stats?.review : undefined;
  const author = related?.author;
  // A Read book's highlights stand in its look back; more than fit there keep
  // their list below as well. The card waits for them, or it would jump.
  const back = b.status === "read" && stats && !highlights.isPending;
  const quotes = highlights.data?.pages[0];
  const listed = b.status !== "read" || (back ? (quotes?.total ?? 0) > CARD_QUOTES : statsQ.isError);

  return (
    <article className={`bp st-${b.status} ${readable(b) ? "has-open" : ""}`} style={style}>
      <section className="bp-ban">
        <div className="bp-bg" />
        <div className="bp-top">
          <Head b={b} related={related} />
          <Actions b={b} stats={stats} />
        </div>
        <div className="bp-fade">
          <Figures b={b} stats={stats} related={related} />
        </div>
        <div className="bp-cover">
          <Cover url={b.coverUrl} color={b.coverColor} title={b.title} full />
        </div>
        {b.status === "reading" && (
          <span className="bp-cvbar" role="progressbar" aria-label="Progress" aria-valuenow={pct(stats?.progress ?? b.progress)} aria-valuemin={0} aria-valuemax={100}>
            <i style={{ width: `${pct(stats?.progress ?? b.progress)}%` }} />
          </span>
        )}
        <div ref={sentinel} className="bp-sentinel" />
      </section>

      <section className="bp-under">
        <About b={b} />
        {fromSearch && <BookTextSearch bookId={b.id} />}
      </section>

      {back && <LookBack stats={stats} quotes={quotes?.items ?? []} />}

      {(series || review || author) && (
        <section className="bp-sec bp-rowx">
          {series && <SeriesRow b={b} series={series} stats={stats} />}
          {review ? <Review b={b} review={review} /> : author && <Piles author={author} beside={!!series} />}
        </section>
      )}
      {review && author && (
        <section className="bp-sec">
          <Piles author={author} beside={false} />
        </section>
      )}
      {listed && <Highlights bookId={b.id} />}

      <SlimBar b={b} stats={stats} on={slim} />
    </article>
  );
}

// ---- banner ----

function Head({ b, related }: { b: Book; related?: BookRelated }) {
  const year = b.publishedDate?.slice(0, 4);
  const n = related?.series?.books.length;
  const head = useRef<HTMLDivElement>(null);
  const byline = b.authors.map((a) => a.name).join() + (year ?? "");
  // On a phone the button ends flush with the text above it; CSS cannot know
  // where wrapped text ends, so it is measured. Wider windows ignore --open-w.
  useLayoutEffect(() => {
    const el = head.current;
    if (!el) return;
    const fit = () => el.style.setProperty("--open-w", `${openWidth(textWidth(el.querySelector(".bp-by")!), textWidth(el.querySelector("h1")!))}px`);
    fit();
    const size = new ResizeObserver(fit);
    size.observe(el);
    return () => size.disconnect();
  }, [b.title, byline]);
  return (
    <div className="bp-head" ref={head}>
      <div className="bp-kick">
        {b.series ? (
          <>
            <Link to={`/series/${b.series.id}`}>{b.series.name}</Link>
            {b.series.index != null && ` · Book ${fmtIndex(b.series.index)}${n ? ` of ${n}` : ""}`}
          </>
        ) : (
          "Standalone"
        )}
      </div>
      <h1 title={b.title}>{b.title}</h1>
      <p className="bp-by">
        {b.authors.map((a, i) => (
          <span key={a.id}>
            {i > 0 && ", "}
            <Link to={`/authors/${a.id}`}>{a.name}</Link>
          </span>
        ))}
        {year && <> · {year}</>}
      </p>
      {readable(b) && <OpenBook id={b.id} className="bp-open" />}
    </div>
  );
}

/** Status, Up next and Hardcover: the same in the banner and the slim bar. */
function Actions({ b, stats }: { b: Book; stats?: BookStats }) {
  return (
    <div className="bp-acts">
      <StatusPill b={b} />
      <UpNextPill b={b} />
      <ListenedPill b={b} stats={stats} />
      {stats?.hardcoverUrl && (
        <a className="bp-pill line" href={stats.hardcoverUrl} target="_blank" rel="noreferrer" title="Open on hardcover.app">
          <Icon name="external" size={15} stroke={2.2} />
          Hardcover
        </a>
      )}
    </div>
  );
}

function StatusPill({ b }: { b: Book }) {
  const upd = useUpdateReading(b.id, useShownHere());
  const btn = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const set = (status: ReadingStatus) => {
    setOpen(false);
    if (status !== b.status) upd.mutate({ status });
  };
  const kind = b.status === "reading" ? "tint" : b.status === "read" ? "dark" : "line";
  return (
    <>
      <button ref={btn} type="button" className={`bp-pill ${kind}`} onClick={() => setOpen((o) => !o)} aria-expanded={open} aria-haspopup="dialog">
        {b.status === "read" && <Icon name="check" size={15} stroke={2.6} />}
        {statusLabel(b.status)}
        <Icon name="down" size={13} stroke={2.6} />
      </button>
      {open && (
        <Popover anchor={btn.current} onClose={() => setOpen(false)} width={220}>
          <div className="bp-menu" role="radiogroup" aria-label="Reading status">
            {STATUS.map((s) => (
              <button key={s.key} type="button" role="radio" aria-checked={b.status === s.key} className={b.status === s.key ? "on" : ""} onClick={() => set(s.key)}>
                <Icon name={s.icon} size={15} />
                {s.label}
              </button>
            ))}
          </div>
        </Popover>
      )}
      {upd.isError && <p className="error small bp-err">Could not save: {String(upd.error)}</p>}
    </>
  );
}

/** Puts the book on the owner's Up next list, or takes it off (owner, 2026-12-26). */
function UpNextPill({ b }: { b: Book }) {
  const { data } = useBookUpNext(b.id, b.status);
  const set = useSetUpNext(b.id);
  if (!data?.available) return null;
  const note =
    data.waiting === "link"
      ? "Goes on Up next once the book is matched on Hardcover"
      : data.waiting
        ? "Hardcover did not take the change yet; it is tried again"
        : undefined;
  return (
    <>
      <button
        type="button"
        className="bp-pill line"
        aria-pressed={data.on}
        disabled={set.isPending}
        title={data.on ? "Take it off your Up next list" : "Put it on your Up next list, here and on Hardcover"}
        onClick={() => set.mutate({ on: !data.on })}
      >
        <Icon name={data.on ? "check" : "plus"} size={14} stroke={2.6} />
        Up next
      </button>
      {set.isError ? (
        <p className="error small bp-err">Could not save: {reason(set.error)}</p>
      ) : (
        note && <p className="small bp-err bp-note">{note}</p>
      )}
    </>
  );
}

/** Listened to instead of read (Read books only): counts as a book, not as pages. The server guesses; this corrects it. */
function ListenedPill({ b, stats }: { b: Book; stats?: BookStats }) {
  const set = useSetListened(useShownHere());
  if (b.status !== "read" || stats?.listened === undefined) return null;
  const on = set.isPending ? set.variables.listened : stats.listened;
  return (
    <>
      <button
        type="button"
        className="bp-pill line"
        aria-pressed={on}
        disabled={set.isPending}
        title={on ? "Counts as an audiobook. Click if you read it" : "Click if you listened to it: its pages then don’t count in the stats"}
        onClick={() => set.mutate({ bookId: b.id, listened: !on })}
      >
        <Icon name={on ? "check" : "headphones"} size={14} stroke={2.4} />
        Listened
      </button>
      {set.isError && <p className="error small bp-err">Could not save: {reason(set.error)}</p>}
    </>
  );
}

type Cell = { v: ReactNode; unit?: string; label: string };

/** The numbers in the fade: one big figure, the rest in a row, the end date on the right. */
function Figures({ b, stats: s, related }: { b: Book; stats?: BookStats; related?: BookRelated }) {
  if (!s) return <div className="bp-srow" />;
  const day = (d?: string) => (d ? fmtDay(d) : undefined);
  const cells: (Cell | false | undefined)[] = [];
  let hero: ReactNode = null;
  let fin: Cell | undefined;

  switch (b.status) {
    case "reading":
    case "dnf": {
      hero = (
        <div className="bp-sc bp-hero">
          <b>
            {pct(s.progress)}
            <small>%</small>
          </b>
          <span>{s.page != null && s.pageCount ? `Page ${s.page} of ${s.pageCount}` : "Progress"}</span>
        </div>
      );
      if (b.status === "reading") {
        cells.push(
          s.pagesLeft != null && { v: s.pagesLeft, unit: "pages", label: "Left" },
          s.minutesLeft != null && { v: fmtMinutes(s.minutesLeft), label: "Time left" },
          s.pagesPerDay != null && { v: fmtPace(s.pagesPerDay), unit: "p/day", label: "Pace" },
          s.days != null && { v: s.days, label: "Day" },
          s.startedAt != null && { v: day(s.startedAt), label: "Started" },
        );
        if (s.finishForecast) fin = { v: day(s.finishForecast), label: "Finish forecast" };
      } else {
        cells.push(
          s.days != null && { v: s.days, unit: s.days === 1 ? "day" : "days", label: "Read for" },
          s.pagesPerDay != null && { v: fmtPace(s.pagesPerDay), unit: "p/day", label: "Pace" },
          s.minutesSpent != null && { v: fmtMinutes(s.minutesSpent), label: "Time spent" },
          s.startedAt != null && { v: day(s.startedAt), label: "Started" },
        );
      }
      break;
    }
    case "want": {
      hero = s.pageCount ? (
        <div className="bp-sc bp-hero">
          <b>{s.pageCount}</b>
          <span>Pages</span>
        </div>
      ) : null;
      const rs = related?.series;
      const prev = rs?.position && rs.position > 1 ? rs.books[rs.position - 2] : undefined;
      cells.push(
        s.minutesLeft != null && { v: fmtMinutes(s.minutesLeft), label: "Reading time" },
        s.daysAtPace != null && { v: s.daysAtPace, unit: s.daysAtPace === 1 ? "day" : "days", label: "At your pace" },
        prev?.status === "reading" && {
          v: pct(prev.progress),
          unit: "%",
          label: `Book ${prev.series?.index != null ? fmtIndex(prev.series.index) : rs!.position! - 1}, reading now`,
        },
        rs?.position != null && { v: rs.position, unit: `of ${rs.books.length}`, label: "In the series" },
      );
      if (s.finishForecast) fin = { v: day(s.finishForecast), label: "Finish by" };
      break;
    }
    case "read": {
      hero = <RatingHero b={b} />;
      cells.push(
        s.startedAt != null && { v: day(s.startedAt), label: "Started" },
        s.days != null && { v: s.days, unit: s.days === 1 ? "day" : "days", label: "Start to finish" },
        s.pagesPerDay != null && { v: fmtPace(s.pagesPerDay), unit: "p/day", label: "Pace" },
        s.minutesSpent != null && { v: fmtMinutes(s.minutesSpent), label: "Reading time" },
        s.pageCount != null && { v: s.pageCount, label: "Pages" },
        s.highlights > 0 && { v: s.highlights, label: s.highlights === 1 ? "Highlight" : "Highlights" },
      );
      if (s.finishedAt) fin = { v: day(s.finishedAt), label: "Finished" };
      break;
    }
  }
  return (
    <div className="bp-srow">
      {hero}
      <div className="bp-stats">
        {cells.filter((c): c is Cell => !!c).map((c) => (
          <StatCell key={c.label} c={c} />
        ))}
      </div>
      {fin && <StatCell c={fin} className="bp-fin" />}
    </div>
  );
}

function StatCell({ c, className = "" }: { c: Cell; className?: string }) {
  return (
    <div className={`bp-sc ${className}`}>
      <b>
        {c.v}
        {c.unit && <small>{c.unit}</small>}
      </b>
      <span>{c.label}</span>
    </div>
  );
}

/** Big stars for a Read book: half steps, clicking the current rating clears it. */
function RatingHero({ b }: { b: Book }) {
  const upd = useUpdateReading(b.id);
  const value = b.rating ?? 0;
  return (
    <div className="bp-sc bp-hero bp-rate">
      <RatingStars value={value} onRate={(rating) => upd.mutate({ rating })} />
      <span>{value > 0 ? `Your rating · ${value}` : "Rate it"}</span>
    </div>
  );
}

/** Static stars (the review heading). */
function Stars({ value }: { value: number }) {
  return (
    <span className="bp-stars static" aria-label={`${value} of 5 stars`}>
      {[1, 2, 3, 4, 5].map((n) => (
        <span key={n} className="bp-star">
          <Star />
          <span className="bp-star-fill" style={{ width: `${Math.max(0, Math.min(1, value - (n - 1))) * 100}%` }}>
            <Star />
          </span>
        </span>
      ))}
    </span>
  );
}

// ---- below the banner ----

function About({ b }: { b: Book }) {
  const [all, setAll] = useState(false);
  const text = useRef<HTMLDivElement>(null);
  const clipped = useClipped(text, all, b.description);
  const { data: shelves } = useBookShelves(b.id);
  const facts = [
    b.publisher,
    b.publishedDate?.slice(0, 4),
    b.pageCount ? `${b.pageCount.toLocaleString()} pages` : undefined,
    b.isbn ? `ISBN ${b.isbn}` : undefined,
    b.language ? languageName(b.language) : undefined,
    formats(b),
  ].filter(Boolean);
  return (
    <>
      <p className="bp-lbl">
        About the book
        {(clipped || all) && (
          <button type="button" className="bp-lnk" onClick={() => setAll(!all)}>
            {all ? "Show less" : "Show all"}
          </button>
        )}
      </p>
      {b.description ? (
        <div ref={text} className={`bp-desc ${all ? "all" : ""}`} dangerouslySetInnerHTML={{ __html: b.description }} />
      ) : (
        "description" in b && <p className="bp-desc muted">No description yet.</p>
      )}
      <div className="bp-fine">
        <span>{facts.join(" · ")}</span>
        {b.otherEdition && <span>Other edition · Hardcover metadata only</span>}
        <Downloads b={b} />
        <EditBook b={b} />
        <ChangeMatch b={b} />
        <DeleteBooks ids={[b.id]} />
        {shelves && shelves.length > 0 && (
          <span className="bp-shelves">
            On{" "}
            {shelves.map((s, i) => (
              <span key={s.id}>
                {i > 0 && ", "}
                <Link to={`/shelves/${s.id}`}>{s.name}</Link>
              </span>
            ))}
          </span>
        )}
        <MetadataSourceNote b={b} />
      </div>
    </>
  );
}

/** Download the EPUB as it was uploaded. */
function Downloads({ b }: { b: Book }) {
  if (!(b.files ?? []).some((f) => f.format === "epub")) return null;
  return (
    <a className="bp-lnk bp-dl" href={absoluteUrl(`/api/books/${b.id}/files/epub`)} download title="Download the EPUB as uploaded">
      <Icon name="download" size={14} stroke={2.4} />
      Download
    </a>
  );
}

function SeriesRow({ b, series, stats }: { b: Book; series: NonNullable<BookRelated["series"]>; stats?: BookStats }) {
  const n = series.books.length;
  return (
    <div className="bp-series">
      <p className="bp-lbl">
        {series.name}
        {series.position != null && ` · book ${series.position} of ${n}`}
        <Link className="bp-lnk" to={`/series/${series.id}`}>
          Whole series
        </Link>
      </p>
      <div className="bp-shelf">
        {series.books.map((x) => {
          const here = x.id === b.id;
          const status = here ? b.status : x.status;
          const tag = here ? "This book" : x.id === series.upNextId ? "Up next" : status === "reading" ? "Reading now" : undefined;
          const progress = here ? (stats?.progress ?? b.progress) : x.progress;
          const fill = status === "read" ? 100 : status === "reading" || status === "dnf" ? pct(progress) : 0;
          const rating = here ? b.rating : x.rating;
          const sub =
            status === "read" && rating ? `Read · ★ ${rating}` : status === "reading" ? `Reading · ${pct(progress)}%` : statusLabel(status);
          const cls = `bp-sb ${here ? "here" : ""} ${status === "want" && !here ? (x.id === series.upNextId ? "next" : "later") : ""}`;
          const body = (
            <>
              {tag && <span className="bp-tag">{tag}</span>}
              <Cover url={x.coverUrl} color={x.coverColor} title={x.title} className="s" />
              <span className="bp-seg">
                <i style={{ width: `${fill}%` }} />
              </span>
              <b>
                {x.series?.index != null && `${fmtIndex(x.series.index)} · `}
                {x.title}
              </b>
              <small>{sub}</small>
            </>
          );
          return here ? (
            <div key={x.id} className={cls} aria-current="page">
              {body}
            </div>
          ) : (
            <Link key={x.id} to={`/books/${x.id}`} className={cls}>
              {body}
            </Link>
          );
        })}
      </div>
    </div>
  );
}

function Review({ b, review }: { b: Book; review: NonNullable<BookStats["review"]> }) {
  const [all, setAll] = useState(false);
  const [spoil, setSpoil] = useState(!review.spoilers);
  const text = useRef<HTMLDivElement>(null);
  const clipped = useClipped(text, all, review.text);
  const paras = review.text.split(/\n\s*\n/).map((p) => p.trim()).filter(Boolean);
  return (
    <div className="bp-rv">
      <p className="bp-lbl">Your review</p>
      {b.rating ? (
        <div className="bp-rv-hd">
          <Stars value={b.rating} />
          <b>{b.rating}</b>
        </div>
      ) : null}
      <div ref={text} className={`bp-rv-text ${all ? "all" : ""} ${spoil ? "" : "hidden"}`}>
        {paras.map((p, i) => (
          <p key={i}>{p}</p>
        ))}
      </div>
      <p className="bp-rv-meta">
        {review.reviewedAt && <span>Written {fmtDay(review.reviewedAt)}</span>}
        {!spoil && (
          <button type="button" className="bp-lnk" onClick={() => setSpoil(true)}>
            Contains spoilers · Show
          </button>
        )}
        {spoil && (clipped || all) && (
          <button type="button" className="bp-lnk" onClick={() => setAll(!all)}>
            {all ? "Show less" : "Read all"}
          </button>
        )}
        {review.url && (
          <a className="bp-lnk" href={review.url} target="_blank" rel="noreferrer">
            <Icon name="external" size={13} stroke={2.4} /> On Hardcover
          </a>
        )}
      </p>
    </div>
  );
}

function Piles({ author, beside }: { author: NonNullable<BookRelated["author"]>; beside: boolean }) {
  return (
    <div className="bp-au">
      <p className="bp-lbl">
        More by {author.name}
        <Link className="bp-lnk" to={`/authors/${author.id}`}>
          All {author.bookCount}
        </Link>
      </p>
      <div className={`bp-piles ${beside ? "beside" : ""}`}>
        {author.groups.map((g) => (
          <Pile key={g.seriesId ?? `b${g.books[0].id}`} g={g} />
        ))}
      </div>
    </div>
  );
}

function Pile({ g }: { g: RelatedGroup }) {
  const shown = g.books.slice(0, 5);
  const to = g.seriesId ? `/series/${g.seriesId}` : `/books/${g.books[0].id}`;
  return (
    <Link className="bp-pile" to={to}>
      <span className="bp-stk" style={{ ["--n" as string]: shown.length }}>
        {shown.map((x, i) => (
          <Cover key={x.id} url={x.coverUrl} color={x.coverColor} title={x.title} className="s" style={{ ["--i" as string]: i }} />
        ))}
      </span>
      <b>{g.name}</b>
      <small>{pileSub(g)}</small>
    </Link>
  );
}

/** "5 books · Want to read", "3 books · 1 read", "Book 2 · Reading", "Standalone · Read". */
function pileSub(g: RelatedGroup): string {
  const books = g.books;
  if (books.length === 1) {
    const x = books[0];
    const where = !g.seriesId ? "Standalone" : x.series?.index != null ? `Book ${fmtIndex(x.series.index)}` : "1 book";
    return `${where} · ${statusLabel(x.status)}`;
  }
  const read = books.filter((x) => x.status === "read").length;
  const reading = books.filter((x) => x.status === "reading").length;
  const state = read === books.length ? "all read" : reading ? `${reading} reading` : read ? `${read} read` : "Want to read";
  return `${books.length} books · ${state}`;
}

function Highlights({ bookId }: { bookId: number }) {
  const { data, hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage } = useBookHighlights(bookId);
  const [all, setAll] = useState(false);
  const quotes = data?.pages.flatMap((p) => p.items) ?? [];
  // The server's count, not the loaded rows: a book can have more than one page.
  const total = data?.pages[0]?.total ?? 0;
  // "All" means all: load the remaining pages once the owner asks for them.
  useEffect(() => {
    if (all && hasNextPage && !isFetchingNextPage && !isFetchNextPageError) void fetchNextPage();
  }, [all, hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage]);
  if (quotes.length === 0) return null;
  const shown = all ? quotes : quotes.slice(0, 3);
  return (
    <section className="bp-sec">
      <p className="bp-lbl">
        Highlights
        {total > 3 ? (
          <button type="button" className="bp-lnk" onClick={() => setAll(!all)}>
            {all ? "Show fewer" : `All ${total}`}
          </button>
        ) : (
          <span className="bp-count">{total}</span>
        )}
      </p>
      <div className="bp-qs" style={{ ["--n" as string]: Math.min(3, quotes.length) }}>
        {shown.map((h) => (
          <figure key={h.id} className="bp-q">
            <blockquote>{h.text || h.note}</blockquote>
            {h.text && h.note && <p className="bp-q-note">{h.note}</p>}
            <figcaption>{[whereLabel(h), h.source === "web" ? "from the web reader" : "from your Kobo"].filter(Boolean).join(" · ")}</figcaption>
          </figure>
        ))}
      </div>
      {all && hasNextPage && (
        <p className="bp-count bp-more">
          {isFetchNextPageError ? (
            <>
              Could not load the rest.{" "}
              <button type="button" className="bp-lnk" onClick={() => void fetchNextPage()}>
                Try again
              </button>
            </>
          ) : (
            "Loading the rest…"
          )}
        </p>
      )}
    </section>
  );
}

/**
 * True while a line-clamped block hides some of its text. Measured, not
 * guessed from the text's length: a short review or description with long
 * words or many lines is clipped too, and a wider window may show it all.
 * Re-measured when the block resizes; not while it is expanded (nothing is
 * hidden then, and the toggle stays to fold it back).
 */
function useClipped(ref: RefObject<HTMLElement | null>, expanded: boolean, content: unknown): boolean {
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || expanded) return;
    const measure = () => setClipped(el.scrollHeight > el.clientHeight + 2);
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [ref, expanded, content]);
  return clipped;
}

// ---- slim bar ----

/** True once the banner's bottom edge has scrolled under the top of the window. */
function useSlim(sentinel: React.RefObject<HTMLDivElement | null>) {
  const [on, setOn] = useState(false);
  useEffect(() => {
    const el = sentinel.current;
    if (!el) return;
    const io = new IntersectionObserver(([e]) => setOn(!e.isIntersecting && e.boundingClientRect.top < 40), { rootMargin: "-40px 0px 0px 0px" });
    io.observe(el);
    return () => io.disconnect();
  });
  return on;
}

function SlimBar({ b, stats: s, on }: { b: Book; stats?: BookStats; on: boolean }) {
  let line: ReactNode = null;
  if (s) {
    if (b.status === "reading" || b.status === "dnf") {
      line = (
        <>
          <b>{pct(s.progress)}%</b>
          {s.page != null && s.pageCount ? ` · page ${s.page} of ${s.pageCount}` : ""}
          {b.status === "reading" && s.finishForecast ? ` · finish ${fmtDay(s.finishForecast)}` : ""}
        </>
      );
    } else if (b.status === "want") {
      line = s.pageCount ? (
        <>
          <b>{s.pageCount}</b> pages{s.minutesLeft ? ` · ${fmtMinutes(s.minutesLeft)}` : ""}
          {s.daysAtPace ? ` · ${s.daysAtPace} days at your pace` : ""}
        </>
      ) : null;
    } else {
      line = (
        <>
          {b.rating ? <b>★ {b.rating}</b> : null}
          {s.startedAt && s.finishedAt ? `${b.rating ? " · " : ""}${fmtDay(s.startedAt)} to ${fmtDay(s.finishedAt)}` : ""}
          {s.days ? ` · ${s.days} ${s.days === 1 ? "day" : "days"}` : ""}
        </>
      );
    }
  }
  return (
    <div className={`bp-slim ${on ? "on" : ""}`} aria-hidden={!on} inert={!on}>
      <Cover url={b.coverUrl} color={b.coverColor} title={b.title} />
      <div className="bp-slim-t">
        {b.title}
        <small>{b.authors.map((a) => a.name).join(", ")}</small>
      </div>
      <span className="bp-slim-st">{line}</span>
      <span className="bp-slim-sp" />
      <Actions b={b} stats={s} />
      {b.status === "reading" && <span className="bp-slim-bar" style={{ width: `${pct(s?.progress ?? b.progress)}%` }} />}
    </div>
  );
}

// ---- helpers ----

const pct = (p?: number) => Math.round((p ?? 0) * 100);

/** The web reader opens the KEPUB, which is made shortly after an import. */
const readable = (b: Book) => !!b.files?.some((f) => f.format === "kepub");

function formats(b: Book): string | undefined {
  const f = new Set((b.files ?? []).map((x) => x.format));
  if (f.has("epub") && f.has("kepub")) return "EPUB and KEPUB";
  if (f.has("kepub")) return "KEPUB";
  if (f.has("epub")) return "EPUB";
  return undefined;
}
