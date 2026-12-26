// One uncertain (or missing) Hardcover match: the library book on the left,
// Hardcover's candidates and a search on the right. Picking a book links it,
// and Hardcover's details (title, authors, series, cover, …) are applied in
// the background. The same screen asks about a linked book whose Hardcover
// record was merged or deleted: link another one, or keep the book as it is.
import { useEffect, useState } from "react";
import { Link } from "react-router";
import { useBook } from "../api/library";
import { KIND_GONE, useHardcoverMatch, type HardcoverBook, type ReviewItem } from "../api/review";
import { Icon } from "../library/icons";
import { Cover } from "../library/parts";
import { MatchPicker } from "./MatchPicker";
import { Choice } from "./ReviewPage";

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
  const [found, setFound] = useState<HardcoverBook[]>([]);

  // Start with the best candidate picked when it is a fair guess.
  const best = match?.candidates[0];
  useEffect(() => {
    if (picked == null && best && best.score >= 0.5) setPicked(best.book.id);
  }, [best?.book.id]); // eslint-disable-line react-hooks/exhaustive-deps

  const gone = item.kind === KIND_GONE;
  const pickedBook = [...(match?.candidates ?? []).map((c) => c.book), ...found].find((h) => h.id === picked);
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
          <MatchPicker
            self={b.id}
            candidates={match?.candidates}
            isPending={isPending}
            hide={gone ? (h) => h.libraryBookIds.includes(b.id) : undefined}
            picked={picked}
            pick={setPicked}
            link={(id) => decide("link", id)}
            onFound={setFound}
          />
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
