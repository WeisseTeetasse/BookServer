// /books/:id: one book as an open spread. Cover on the left over its own
// colour, everything about it on the right. Reading status, progress and
// rating change in place (optimistic; the server confirms).
import { useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import type { Book } from "../api/client";
import { useBook, useBookWindow, useUpdateReading, type ReadingStatus } from "../api/library";
import { Icon } from "./icons";
import { BookTile, Cover, Empty, STATUS, fmtIndex } from "./parts";
import { MetadataSourceNote } from "../review/MetadataSettings";
import "./library.css";

export function BookPage() {
  const id = Number(useParams().bookId);
  const { data: b, isError, isPending } = useBook(id);
  const nav = useNavigate();
  const back = () => (history.length > 1 ? nav(-1) : nav("/library"));

  useEffect(() => {
    window.scrollTo(0, 0);
  }, [id]);

  if (isError) {
    return (
      <div className="lib">
        <Empty icon="book" title="This book is not in the library">
          <Link className="lnk" to="/library">
            Back to the library
          </Link>
        </Empty>
      </div>
    );
  }
  if (isPending || !b) return <div className="bk bk-loading" />;

  const full = "description" in b || "files" in b; // false while showing the grid's summary
  const year = b.publishedDate?.slice(0, 4);
  return (
    <article className="bk" style={{ ["--cc" as string]: b.coverColor ?? "#8c7f6a" }}>
      <aside className="bk-left">
        <div className="bk-cover">
          <Cover url={b.coverUrl} color={b.coverColor} title={b.title} full />
        </div>
        <Facts b={b} />
      </aside>

      <div className="bk-main">
        <button type="button" className="back" onClick={back}>
          <Icon name="left" size={15} stroke={2.3} />
          Back
        </button>
        {b.series && (
          <Link className="kick" to={`/series/${b.series.id}`}>
            {b.series.name}
            {b.series.index != null && ` · Book ${fmtIndex(b.series.index)}`}
          </Link>
        )}
        <h1>{b.title}</h1>
        {b.subtitle && <p className="bk-sub">{b.subtitle}</p>}
        <p className="by">
          {b.authors.map((a, i) => (
            <span key={a.id}>
              {i > 0 && ", "}
              <Link to={`/authors/${a.id}`}>{a.name}</Link>
            </span>
          ))}
          {year && <> · {year}</>}
          {b.pageCount ? <> · {b.pageCount.toLocaleString()} pages</> : null}
        </p>
        <MetadataSourceNote b={b} />

        <ReadingControls b={b} />

        {b.description ? (
          <div className="bk-desc" dangerouslySetInnerHTML={{ __html: b.description }} />
        ) : (
          full && <p className="bk-desc muted">No description yet.</p>
        )}
        {b.tags && b.tags.length > 0 && (
          <div className="tags">
            {b.tags.map((t) => (
              <span key={t}>{t}</span>
            ))}
          </div>
        )}

        {b.series && <Strip title={`More in ${b.series.name}`} filter={{ seriesId: b.series.id, sort: "series", order: "asc" }} self={b.id} />}
        {b.authors[0] && (
          <Strip
            title={`More by ${b.authors[0].name}`}
            filter={{ authorId: b.authors[0].id, sort: "added", order: "desc" }}
            self={b.id}
            skipSeries={b.series?.id}
            link={`/authors/${b.authors[0].id}`}
          />
        )}
      </div>
    </article>
  );
}

function ReadingControls({ b }: { b: Book }) {
  const upd = useUpdateReading(b.id);
  const set = (status: ReadingStatus) => status !== b.status && upd.mutate({ status });
  return (
    <div className="bk-reading">
      <div className="seg status" role="radiogroup" aria-label="Reading status">
        {STATUS.filter((s) => s.key !== "unread" || b.status === "unread").map((s) => (
          <button
            key={s.key}
            type="button"
            role="radio"
            aria-checked={b.status === s.key}
            className={b.status === s.key ? "on" : ""}
            onClick={() => set(s.key)}
          >
            <Icon name={s.icon} size={15} />
            {s.label}
          </button>
        ))}
        {b.status !== "unread" && (
          <button type="button" className="seg-x" onClick={() => set("unread")} title="Clear reading status">
            <Icon name="x" size={14} stroke={2.3} />
          </button>
        )}
      </div>
      {(b.status === "reading" || b.status === "dnf") && (
        <ProgressSlider value={b.progress ?? 0} pages={b.pageCount} onCommit={(progress) => upd.mutate({ progress })} />
      )}
      <Stars value={b.rating ?? 0} onChange={(rating) => upd.mutate({ rating })} />
      {upd.isError && <p className="error small">Could not save: {String(upd.error)}</p>}
    </div>
  );
}

function ProgressSlider({ value, pages, onCommit }: { value: number; pages?: number; onCommit: (v: number) => void }) {
  const [v, setV] = useState(Math.round(value * 100));
  useEffect(() => setV(Math.round(value * 100)), [value]);
  const commit = () => v !== Math.round(value * 100) && onCommit(v / 100);
  return (
    <div className="bk-prog">
      <input
        type="range"
        min={0}
        max={100}
        value={v}
        style={{ ["--v" as string]: `${v}%` }}
        onChange={(e) => setV(Number(e.target.value))}
        onPointerUp={commit}
        onKeyUp={commit}
        onBlur={commit}
        aria-label="Progress"
      />
      <output>{v} %</output>
      {pages ? <small>Page {Math.round((v / 100) * pages)} of {pages}</small> : null}
    </div>
  );
}

function Stars({ value, onChange }: { value: number; onChange: (v: number) => void }) {
  const [hover, setHover] = useState<number | null>(null);
  const shown = hover ?? value;
  return (
    <div className="bk-rate">
      <span className="lbl">Your rating</span>
      <span className="stars" onMouseLeave={() => setHover(null)} role="group" aria-label="Rating">
        {[1, 2, 3, 4, 5].map((n) => {
          const fill = Math.max(0, Math.min(1, shown - (n - 1)));
          return (
            <span key={n} className="star">
              <Icon name="star" size={22} stroke={1.6} />
              <span className="star-fill" style={{ width: `${fill * 100}%` }}>
                <Icon name="star" size={22} stroke={1.6} />
              </span>
              {[n - 0.5, n].map((r) => (
                <button
                  key={r}
                  type="button"
                  className={r % 1 ? "half l" : "half r"}
                  aria-label={`${r} stars`}
                  onMouseEnter={() => setHover(r)}
                  onFocus={() => setHover(r)}
                  onBlur={() => setHover(null)}
                  onClick={() => onChange(r === value ? 0 : r)}
                />
              ))}
            </span>
          );
        })}
      </span>
      {value > 0 && <span className="muted small">{value} of 5</span>}
    </div>
  );
}

function Facts({ b }: { b: Book }) {
  const date = (s?: string) => (s ? new Date(s).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" }) : undefined);
  const size = (n: number) => (n > 1e6 ? `${(n / 1e6).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1e3))} kB`);
  const rows: [string, string | undefined][] = [
    ...((b.files ?? []).map((f) => [f.format === "kepub" ? "For Kobo" : "Original", `${f.format.toUpperCase()} · ${size(f.size)}`]) as [string, string][]),
    ["Publisher", b.publisher],
    ["Published", b.publishedDate],
    ["Language", b.language?.toUpperCase()],
    ["ISBN", b.isbn],
    ["Added", date(b.addedAt)],
    ["Started", date(b.startedAt)],
    ["Finished", date(b.finishedAt)],
  ];
  return (
    <dl className="bk-facts">
      {rows
        .filter(([, v]) => v)
        .map(([k, v]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{v}</dd>
          </div>
        ))}
    </dl>
  );
}

function Strip({
  title,
  filter,
  self,
  skipSeries,
  link,
}: {
  title: string;
  filter: Parameters<typeof useBookWindow>[0];
  self: number;
  skipSeries?: number;
  link?: string;
}) {
  const win = useBookWindow(filter, [0, 0]);
  const items = Array.from({ length: Math.min(win.total, 40) }, (_, i) => win.at(i))
    .filter((x) => x && x.id !== self && (!skipSeries || x.series?.id !== skipSeries))
    .slice(0, 16);
  if (items.length === 0) return null;
  return (
    <section className="bk-strip">
      <h4>
        {title}
        {link && win.total > 17 && (
          <Link to={link} className="lnk">
            All {win.total}
          </Link>
        )}
      </h4>
      <div className="strip">{items.map((x) => x && <BookTile key={x.id} book={x} />)}</div>
    </section>
  );
}
