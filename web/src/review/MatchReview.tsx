// One uncertain (or missing) Hardcover match: the library book on the left,
// Hardcover's candidates and a search on the right. Picking a book links it,
// and Hardcover's details (title, authors, series, cover, …) are applied in
// the background. The same screen asks about a linked book whose Hardcover
// record was merged or deleted: link another one, or keep the book as it is.
import { useEffect, useState } from "react";
import { Link } from "react-router";
import { useBook } from "../api/library";
import {
  KIND_GONE,
  useHardcoverMatch,
  useHardcoverSearch,
  type HardcoverBook,
  type HardcoverCandidate,
  type ReviewItem,
} from "../api/review";
import { Icon } from "../library/icons";
import { Cover } from "../library/parts";
import { Choice } from "./ReviewPage";

type Row = { book: HardcoverBook; cand?: HardcoverCandidate };

export function MatchReview({
  item,
  decide,
  skip,
}: {
  item: ReviewItem;
  decide: (action: string, choice?: number | null) => void;
  skip?: () => void;
}) {
  const b = useBook(item.book.id).data ?? item.book;
  const { data: match, isPending } = useHardcoverMatch(item.book.id);
  const [picked, setPicked] = useState<number | null>(null);
  const [q, setQ] = useState("");
  const [debounced, setDebounced] = useState("");
  useEffect(() => {
    const t = window.setTimeout(() => setDebounced(q), 300);
    return () => window.clearTimeout(t);
  }, [q]);
  const search = useHardcoverSearch(debounced);

  // Start with the best candidate picked when it is a fair guess.
  const best = match?.candidates[0];
  useEffect(() => {
    if (picked == null && best && best.score >= 0.5) setPicked(best.book.id);
  }, [best?.book.id]); // eslint-disable-line react-hooks/exhaustive-deps

  const gone = item.kind === KIND_GONE;
  const cands: Row[] = (match?.candidates ?? []).map((c) => ({ book: c.book, cand: c }));
  const candIds = new Set(cands.map((r) => r.book.id));
  const found: Row[] = (search.data ?? [])
    // Not the gone record it is linked to; the search may still know that one.
    .filter((h) => !candIds.has(h.id) && !(gone && h.libraryBookIds.includes(b.id)))
    .map((h) => ({ book: h }));
  const all = [...cands, ...found];
  const pickedBook = all.find((r) => r.book.id === picked)?.book;
  const notFound = item.reason === "notFound";
  const full = b as typeof b & { isbn?: string; publishedDate?: string; pageCount?: number };

  return (
    <>
      <p className="rv-lead">
        <Icon name={notFound ? "search" : "alert"} size={18} />
        <span>
          {!gone ? (
            <>
              <b>Which book is this on Hardcover?</b>{" "}
              {notFound ? "Hardcover found nothing that fits." : "Hardcover found books that might be it, but none for sure."}
            </>
          ) : item.reason === "merged" ? (
            <>
              <b>Hardcover merged this book’s entry into another one.</b> Link the book to it, or keep it as it is.
            </>
          ) : (
            <>
              <b>This book’s entry on Hardcover is gone.</b> Link the book to another one, or keep it as it is.
            </>
          )}
        </span>
      </p>
      <div className="rv-spread rv-match">
        <section className="rv-page rv-mine" style={{ ["--cc" as string]: b.coverColor ?? "#8c7f6a" }}>
          <span className="kick">In your library</span>
          <Link to={`/books/${b.id}`} className="rv-cover" title="Open the book">
            <Cover url={b.coverUrl} color={b.coverColor} title={b.title} full />
          </Link>
          <h2>{b.title}</h2>
          <p className="by">{b.authors.map((a) => a.name).join(", ") || "Unknown author"}</p>
          <dl className="rv-facts">
            {(
              [
                ["Series", b.series ? `${b.series.name}${b.series.index != null ? ` · ${b.series.index}` : ""}` : undefined],
                ["Published", full.publishedDate],
                ["ISBN", full.isbn],
                ["Pages", full.pageCount?.toLocaleString()],
              ] as [string, string | undefined][]
            )
              .filter(([, v]) => v)
              .map(([k, v]) => (
                <div key={k}>
                  <dt>{k}</dt>
                  <dd>{v}</dd>
                </div>
              ))}
          </dl>
        </section>

        <section className="rv-page rv-hc">
          <span className="kick">On Hardcover</span>
          {isPending ? (
            <div className="rv-rows">
              {[0, 1, 2].map((i) => (
                <div key={i} className="rv-row sk" />
              ))}
            </div>
          ) : cands.length > 0 ? (
            <div className="rv-rows" role="radiogroup" aria-label="Candidates">
              {cands.map((r) => (
                <HCRow key={r.book.id} row={r} self={b.id} on={picked === r.book.id} pick={setPicked} link={(id) => decide("link", id)} />
              ))}
            </div>
          ) : (
            <p className="rv-none">No candidates. Search for it below.</p>
          )}

          <label className="lib-search rv-search">
            <Icon name="search" size={17} />
            <input
              type="search"
              value={q}
              placeholder={cands.length ? "Not listed? Search Hardcover" : "Search Hardcover by title, author or ISBN"}
              onChange={(e) => setQ(e.target.value)}
              autoFocus={cands.length === 0}
            />
            {q && (
              <button type="button" className="clear" onClick={() => setQ("")} aria-label="Clear">
                <Icon name="x" size={14} stroke={2.4} />
              </button>
            )}
          </label>
          {debounced.trim().length >= 2 &&
            (search.isError ? (
              <p className="rv-none">{(search.error as Error).message}</p>
            ) : search.isPending ? (
              <div className="rv-rows">
                <div className="rv-row sk" />
              </div>
            ) : found.length === 0 ? (
              <p className="rv-none">Nothing else found for “{debounced.trim()}”.</p>
            ) : (
              <div className={`rv-rows ${search.isPlaceholderData ? "stale" : ""}`} role="radiogroup" aria-label="Search results">
                {found.map((r) => (
                  <HCRow key={r.book.id} row={r} self={b.id} on={picked === r.book.id} pick={setPicked} link={(id) => decide("link", id)} />
                ))}
              </div>
            ))}
        </section>
      </div>

      <div className="rv-choices">
        <Choice
          icon="check"
          primary
          disabled={!pickedBook}
          title={pickedBook ? `Link to “${pickedBook.title}”` : "Pick a book to link"}
          onClick={() => pickedBook && decide("link", pickedBook.id)}
        >
          Its title, authors, series, cover and description come from Hardcover.
        </Choice>
        {gone ? (
          <Choice icon="x" title="Keep as it is" onClick={() => decide("keep", null)}>
            The book keeps all its details, but no longer syncs with Hardcover. It is not asked about again.
          </Choice>
        ) : (
          <Choice icon="x" title="Not on Hardcover" onClick={() => decide("noMatch", null)}>
            The book keeps the details from its file and is not asked about again.
          </Choice>
        )}
        {skip && (
          <button type="button" className="rv-skip" onClick={skip}>
            Decide later
          </button>
        )}
      </div>
    </>
  );
}

function HCRow({
  row,
  self,
  on,
  pick,
  link,
}: {
  row: Row;
  self: number;
  on: boolean;
  pick: (id: number) => void;
  link: (id: number) => void;
}) {
  const { book: h, cand } = row;
  const replaces = cand?.reasons.includes("merged");
  const others = h.libraryBookIds.filter((id) => id !== self);
  const series = h.seriesName ? `${h.seriesName}${h.seriesPosition != null ? ` #${h.seriesPosition}` : ""}` : undefined;
  return (
    <div
      role="radio"
      aria-checked={on}
      tabIndex={0}
      className={`rv-row ${on ? "on" : ""}`}
      onClick={() => pick(h.id)}
      onDoubleClick={() => link(h.id)}
      onKeyDown={(e) => {
        if (e.key === " " || e.key === "Enter") {
          e.preventDefault();
          if (e.key === "Enter" && on) link(h.id);
          else pick(h.id);
        }
      }}
      title="Click to pick, double-click to link"
    >
      <span className="rv-row-cv">
        {h.imageUrl ? <img src={h.imageUrl} alt="" loading="lazy" decoding="async" /> : <span>{h.title}</span>}
      </span>
      <span className="rv-row-main">
        <b>
          {h.title}
          {h.subtitle && <span className="sub">: {h.subtitle}</span>}
        </b>
        <small>
          {[h.authors.join(", ") || "Unknown author", h.releaseYear, h.pages ? `${h.pages} pages` : undefined]
            .filter(Boolean)
            .join(" · ")}
        </small>
        {series && <small className="ser">{series}</small>}
        <span className="chips">
          {replaces && <i className="good">Replaces the old entry</i>}
          {cand?.isbnSource === "printed" && <i className="good">ISBN printed in the book</i>}
          {cand?.isbnSource === "metadata" && <i>Same ISBN</i>}
          {others.length > 0 && <i className="warn">Already linked to another book of yours</i>}
          {h.usersCount ? <i className="soft">{h.usersCount.toLocaleString()} readers</i> : null}
        </span>
      </span>
      <span className="rv-row-end">
        {cand && !replaces && <span className="score">{Math.round(cand.score * 100)} %</span>}
        {h.url && (
          <a href={h.url} target="_blank" rel="noreferrer" onClick={(e) => e.stopPropagation()} title="Open on hardcover.app">
            hardcover.app
          </a>
        )}
        <span className="tick">{on && <Icon name="check" size={15} stroke={3} />}</span>
      </span>
    </div>
  );
}
