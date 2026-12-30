// Ratings, genres, moods, authors and highlights.
import { memo, useMemo } from "react";
import { useStatsTaste, type StatsBook, type StatsTaste } from "../api/stats";
import { authorNames, count, num, percent } from "./format";
import { byKey, Bk, Card, Head, Loaded, Nothing, Title, useWidth, useYear, Years } from "./parts";

export function TastePage() {
  const q = useStatsTaste(useYear());
  return <Loaded q={q} name="Taste">{(t) => <Taste t={t} />}</Loaded>;
}

function Taste({ t }: { t: StatsTaste }) {
  const books = useMemo(() => byKey(t.books), [t]);
  const rated = useMemo(() => t.rated.map((k) => books[k]), [t, books]);
  const period = t.year ? `in ${t.year}` : "in all years";
  const g = t.genres;
  return (
    <>
      <Head scope={<Years years={t.years} at={t.year} all />}>Taste</Head>
      <div className="sx-taste">
        <Card title={t.ratingAverage !== undefined ? `You gave ${t.ratingAverage.toFixed(1)} stars on average` : "Your ratings"} sub={`Every book you finished and rated ${period}, stacked at its stars.`}>
          {rated.length > 0 ? <Ratings books={rated} /> : <Nothing>No rated books {period}.</Nothing>}
        </Card>
        <Card title={g.length > 1 ? `Mostly ${g[0].name.toLowerCase()} and ${g[1].name.toLowerCase()}` : "Genres"} sub="Share of your books per genre. A book can have several.">
          {g.length > 0 ? (
            <>
              <div className="sx-genres">
                {g.map((x) => (
                  <div key={x.name}>
                    <span>{x.name}</span>
                    <div className="br" title={`${percent(x.share)}, over all years ${percent(x.shareAll)}`}>
                      <i style={{ width: percent(x.share) }} />
                      {t.year > 0 && <u style={{ left: percent(x.shareAll) }} />}
                    </div>
                    <span>{count(x.books, "book")}</span>
                  </div>
                ))}
              </div>
              {t.year > 0 && (
                <div className="sx-legend">
                  <span>
                    <i /> {t.year}
                  </span>
                  <span>
                    <u /> all years
                  </span>
                </div>
              )}
              <div className="sx-moods">
                {t.moods.map((m) => (
                  <span key={m.name}>
                    {m.name} {m.books}
                  </span>
                ))}
              </div>
            </>
          ) : (
            <Nothing>Genres come from Hardcover with its next full sync.</Nothing>
          )}
        </Card>
        <Card title="Your authors" sub={`The ones you read most ${period}.`}>
          {t.authors.length > 0 ? (
            <div className="sx-authors">
              {t.authors.map((a) => (
                <div key={a.name}>
                  <div>
                    <b>{a.name}</b>
                    <span className="sx-k">
                      {count(a.finished.length, "book")}, {num(a.pages)} pages read
                    </span>
                  </div>
                  <div className="cs">
                    {a.finished.slice(0, 8).map((k) => (
                      <Bk key={k} b={books[k]} w={52} />
                    ))}
                  </div>
                </div>
              ))}
            </div>
          ) : (
            <Nothing>No books finished {period}.</Nothing>
          )}
        </Card>
        <Card title="Most highlighted" sub="Highlights and notes from the Kobo and the web reader.">
          {t.highlighted.length > 0 ? (
            <div className="sx-marked">
              {t.highlighted.map((h) => (
                <div key={h.key}>
                  <Bk b={books[h.key]} w={58} />
                  <div className="t">
                    <Title b={books[h.key]} />
                    <span className="sx-k">{authorNames(books[h.key].authors)}</span>
                  </div>
                  <em>{h.count}</em>
                </div>
              ))}
            </div>
          ) : (
            <Nothing>No highlights {period}.</Nothing>
          )}
        </Card>
      </div>
    </>
  );
}

const STARS = [0.5, 1, 1.5, 2, 2.5, 3, 3.5, 4, 4.5, 5];

function Ratings({ books }: { books: StatsBook[] }) {
  const [ref, W] = useWidth<HTMLDivElement>(700);
  return (
    <div className="sx-swarm" ref={ref}>
      {W > 0 && <Stacks books={books} w={Math.min(46, Math.floor(W / 10) - 4)} />}
    </div>
  );
}

const Stacks = memo(function Stacks({ books, w }: { books: StatsBook[]; w: number }) {
  const h = w * 1.5;
  const piles = STARS.map((r) => books.filter((b) => b.rating === r));
  const deepest = Math.max(...piles.map((p) => p.length));
  const step = Math.min(h * 0.48, deepest > 1 ? (420 - h) / (deepest - 1) : h);
  return (
    <>
      <div className="piles ten" style={{ height: Math.ceil(h + (deepest - 1) * step + 4) }}>
        {piles.map((p, i) => (
          <div key={i}>
            {p.map((b, j) => (
              <Bk key={b.key} b={b} w={w} many style={{ bottom: 2 + (p.length - 1 - j) * step, zIndex: j }} note={`${b.rating} stars`} />
            ))}
          </div>
        ))}
      </div>
      <div className="ticks ten">
        {STARS.map((r) => (
          <span key={r}>
            {r} <b>★</b>
          </span>
        ))}
      </div>
    </>
  );
});
