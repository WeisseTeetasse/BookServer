// How long books take, and the records.
import { memo, useMemo } from "react";
import { useStatsBooks, type StatsBook, type StatsBooks } from "../api/stats";
import { count, num, title } from "./format";
import { byKey, Bk, Card, Head, Loaded, Nothing, useWidth, useYear, Years } from "./parts";

export function BooksPage() {
  const q = useStatsBooks(useYear());
  return <Loaded q={q} name="Books">{(s) => <Figures s={s} />}</Loaded>;
}

const RECORDS: Record<string, [label: string, value: (v: number) => string]> = {
  longest: ["Longest", (v) => count(v, "page")],
  shortest: ["Shortest", (v) => count(v, "page")],
  fastest: ["Fastest read", (v) => `${num(Math.round(v))} pages a day`],
  slowest: ["Took the longest", (v) => count(v, "day")],
  bestRated: ["Best rated", (v) => `${v} stars`],
};

function Figures({ s }: { s: StatsBooks }) {
  const books = useMemo(() => byKey(s.books), [s]);
  const timed = useMemo(() => s.finished.map((k) => books[k]), [s, books]);
  const most = Math.max(1, ...s.byYear.map((y) => y.averageDays));
  const period = s.year ? `in ${s.year}` : "in all years";
  return (
    <>
      <Head scope={<Years years={s.years} at={s.year} all />}>Books</Head>
      {timed.length > 0 ? (
        <Card
          title={`A book takes you ${count(Math.round(s.averageDays), "day")}`}
          sub={`Each cover stands at the number of days from start to finish. Half of these ${count(timed.length, "book")} took ${count(s.medianDays, "day")} or less.${s.noDates ? ` ${count(s.noDates, "more book")} finished without a start date.` : ""}`}
        >
          <Swarm books={timed} />
        </Card>
      ) : (
        <Card title="How long a book takes you">
          <Nothing>No book {period} has both a start and a finish date.</Nothing>
        </Card>
      )}
      <div className="sx-records">
        <Card title={s.year ? "Records of the year" : "Records of all years"} sub={timed.some((b) => b.listened) ? "Audiobooks are left out where pages count." : undefined}>
          {s.records.length > 0 ? (
            <div className="sx-rec">
              {s.records.map((r) => {
                const [label, value] = RECORDS[r.kind] ?? [r.kind, String];
                return (
                  <div key={r.kind}>
                    <Bk b={books[r.key]} />
                    <span className="sx-k">{label}</span>
                    <b>{value(r.value)}</b>
                    <span className="sx-k ell">{title(books[r.key].title)}</span>
                  </div>
                );
              })}
            </div>
          ) : (
            <Nothing>No books finished {period}.</Nothing>
          )}
        </Card>
        {s.byYear.length > 0 && (
          <Card title="Days per book, by year" sub="Average from start to finish.">
            <div className="sx-week green">
              {s.byYear.map((y) => (
                <div key={y.year} className={y.year === s.year ? "on" : ""}>
                  <span>{y.year}</span>
                  <i style={{ width: `${(y.averageDays / most) * 100}%` }} title={count(y.books, "book")} />
                  <span>{count(Math.round(y.averageDays), "day")}</span>
                </div>
              ))}
            </div>
          </Card>
        )}
      </div>
    </>
  );
}

/** Covers stacked over the number of days each book took. */
function Swarm({ books }: { books: StatsBook[] }) {
  const [ref, W] = useWidth<HTMLDivElement>(1300);
  return (
    <div className="sx-swarm" ref={ref}>
      {W > 0 && <Piles books={books} W={W} />}
    </div>
  );
}

const Piles = memo(function Piles({ books, W }: { books: StatsBook[]; W: number }) {
  const max = Math.max(...books.map((b) => b.days!));
  const cols = Math.min(Math.max(max, 2), Math.max(6, Math.floor(W / 34)));
  const bin = Math.ceil(max / cols);
  const n = Math.ceil(max / bin);
  const piles: StatsBook[][] = Array.from({ length: n }, () => []);
  for (const b of books) piles[Math.ceil(b.days! / bin) - 1].push(b);
  const w = Math.min(42, Math.floor(W / n) - 4);
  const h = w * 1.5;
  const deepest = Math.max(...piles.map((p) => p.length));
  // Tall piles overlap instead of growing without end.
  const step = Math.min(h + 3, deepest > 1 ? (440 - h) / (deepest - 1) : h);
  const label = Math.max(1, Math.round(64 / (W / n)));
  return (
    <>
      <div className="piles" style={{ gridTemplateColumns: `repeat(${n}, minmax(0, 1fr))`, height: Math.ceil(h + (deepest - 1) * step + 6) }}>
        {piles.map((p, i) => (
          <div key={i}>
            {p.sort((a, b) => (b.pages ?? 0) - (a.pages ?? 0)).map((b, j) => (
              <Bk key={b.key} b={b} w={w} many style={{ bottom: 3 + j * step, zIndex: p.length - j }} note={count(b.days!, "day")} />
            ))}
          </div>
        ))}
      </div>
      <div className="ticks" style={{ gridTemplateColumns: `repeat(${n}, minmax(0, 1fr))` }}>
        {piles.map((_, i) => (
          <span key={i}>{i % label === 0 && n - i >= label / 2 ? (bin === 1 ? (i === 0 ? "1 day" : i + 1) : `${i * bin + 1}–${(i + 1) * bin}${i === 0 ? " days" : ""}`) : ""}</span>
        ))}
      </div>
    </>
  );
});
