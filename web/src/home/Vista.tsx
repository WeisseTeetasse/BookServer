// The top of the home page: a landscape tinted by the book you are reading,
// with that book standing on its shore. Without a current book it shows a
// greeting. Pure presentation; the data comes from GET /books?status=reading.
import { Fragment, memo, useEffect, useMemo, useState } from "react";
import { Link } from "react-router";
import type { BookSummary } from "../api/client";
import { useBooks, usePref, useSavePref } from "../api/hooks";
import { gone } from "../api/queryClient";
import { useBook } from "../api/library";
import { Icon } from "../components/Icon";
import { OpenBook } from "../components/OpenBook";
import { tintOf } from "../library/parts";
import { BookCover, bookHref, coverSrc } from "../widgets/shared";
import { sceneColors, type SceneColors } from "./sceneColors";
import "./home.css";

const W = 3600;
const H = 620;
const HZ = 400; // horizon

const pine = (x: number, gy: number, s: number) => {
  const f = (v: number) => (v * s).toFixed(1);
  return `M${x.toFixed(0)} ${(gy - 52 * s).toFixed(1)}l${f(-9)} ${f(20)}h${f(5)}l${f(-9)} ${f(18)}h${f(5)}l${f(-9)} ${f(16)}h${f(34)}l${f(-9)} ${f(-16)}h${f(5)}l${f(-9)} ${f(-18)}h${f(5)}z`;
};

/** Mountains over a lake with reflections; colours from the cover, sun position from reading progress. */
const Panorama = memo(function Panorama({ colors: k, progress, seed }: { colors: SceneColors; progress: number; seed: number }) {
  const art = useMemo(() => {
    const wave = (x: number, f: number, ph: number) =>
      Math.sin(x / f + ph + seed) * 0.55 + Math.sin(x / (f * 0.37) + ph * 2.1 + seed) * 0.22 + 0.55;
    const peak = (x: number, base: number, amp: number, f: number, ph: number) =>
      base -
      amp *
        (Math.abs(Math.sin(x / (f * 0.9) + ph + seed)) * 0.62 +
          (0.55 + wave(x, f * 0.45, ph)) * 0.2 +
          Math.abs(Math.sin(x / 53 + ph)) * 0.06);
    const range = (base: number, amp: number, f: number, ph: number) => {
      let d = `M0 ${HZ}L0 ${peak(0, base, amp, f, ph).toFixed(1)}`;
      for (let x = 20; x <= W; x += 20) d += `L${x} ${peak(x, base, amp, f, ph).toFixed(1)}`;
      return d + `L${W} ${HZ}Z`;
    };
    const t = Math.max(0.05, Math.min(0.95, progress));
    const sx = W / 2 + 80 + t * 600;
    const sy = 300 - Math.sin(Math.PI * t) * 200;
    let pines = "";
    for (let i = 0; i < 90; i++) {
      const x = (i * 211 + Math.sin(i * 2.3 + seed) * 60 + W) % W;
      if (Math.abs(x - sx) < 260) continue;
      pines += pine(x, HZ + 5, 0.5 + ((i * 7) % 5) * 0.11);
    }
    const ripples = Array.from({ length: 15 }, (_, i) => {
      const y = HZ + 20 + i * 13;
      const w = 70 + ((i * 53) % 190);
      const x = sx - w / 2 + Math.sin(i * 1.9) * 26;
      return { d: `M${x.toFixed(0)} ${y}h${w}`, o: 0.55 - i * 0.032 };
    });
    const ranges = [range(392, 250, 330, 0.2), range(396, 180, 230, 1.9), range(400, 110, 170, 3.7)];
    return { sx, sy, pines, ripples, ranges };
  }, [progress, seed]);

  const { sx, sy, pines, ripples, ranges } = art;
  const fills = [k.far, k.mid, k.near];
  const layers = ranges.map((d, i) => <path key={i} d={d} style={{ fill: fills[i] }} />);
  const bx = Math.round((sx - 330) / 1.5);
  const by = Math.round((sy + 6) / 1.5);
  return (
    <svg className="scene" viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="xMidYMid slice" aria-hidden="true">
      <defs>
        <linearGradient id="vista-sky" x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" style={{ stopColor: k.skyTop }} />
          <stop offset=".64" style={{ stopColor: k.skyBottom }} />
        </linearGradient>
        <linearGradient id="vista-water" x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" style={{ stopColor: k.water }} />
          <stop offset="1" stopColor="var(--paper)" />
        </linearGradient>
      </defs>
      <rect width={W} height={H} fill="url(#vista-sky)" />
      <circle cx={sx} cy={sy} r="118" style={{ fill: k.halo }} opacity=".55" />
      <circle cx={sx} cy={sy} r="68" style={{ fill: k.sun }} />
      <g transform="scale(1.5)" style={{ color: "#5b5142" }}>
        <path
          d={`M${bx} ${by}q6-7 12 0q6-7 12 0M${bx + 34} ${by - 22}q5-6 10 0q5-6 10 0M${bx - 30} ${by - 14}q4-5 8 0q4-5 8 0`}
          fill="none"
          stroke="currentColor"
          strokeWidth="1.6"
          strokeLinecap="round"
          opacity=".5"
        />
      </g>
      {layers}
      <rect y={HZ} width={W} height={H - HZ} fill="url(#vista-water)" />
      <g transform={`translate(0 ${2 * HZ}) scale(1 -1)`} opacity=".22">
        {layers}
      </g>
      <g strokeWidth="5" strokeLinecap="round" style={{ stroke: k.sun }}>
        {ripples.map((r, i) => (
          <path key={i} d={r.d} opacity={r.o} />
        ))}
      </g>
      <path d={pines} style={{ fill: k.pines }} />
      <rect y={HZ + 3} width={W} height="5" style={{ fill: k.pines }} />
    </svg>
  );
});

function greeting() {
  const h = new Date().getHours();
  return h < 5 ? "Good night" : h < 12 ? "Good morning" : h < 18 ? "Good afternoon" : "Good evening";
}

const authors = (b: BookSummary) => b.authors.map((a) => a.name).join(", ");

const FEATURED_KEY = "web.home.featured";

/**
 * The books being read, with the one shown big first. Which one that is can be
 * chosen ("feature" it); the choice is remembered as a UI preference.
 */
export function useFeaturedBook() {
  const reading = useBooks({ status: "reading", sort: "added", order: "desc", limit: 7 });
  const featured = usePref<number>(FEATURED_KEY);
  const save = useSavePref<number>(FEATURED_KEY);
  const books = reading.data?.items ?? [];
  const listed = books.find((b) => b.id === featured.data);
  // The list holds only the newest few. A chosen book that is not among them
  // is asked for itself; it counts for as long as it is being read.
  const lookup = !!featured.data && !!reading.data && !listed;
  const own = useBook(featured.data ?? 0, lookup);
  // A disabled query can be pending forever. Wait only for active lookups.
  const isPending = reading.isPending || featured.isPending || (lookup && own.isPending);
  const saved = own.data;
  const chosen = listed ?? (lookup && !gone(own.error) && saved?.id === featured.data && saved?.status === "reading" ? saved : undefined);
  const book = isPending ? undefined : chosen ?? books[0];
  const others = book ? books.filter((b) => b.id !== book.id).slice(0, 5) : [];
  return { book, others, isPending, feature: (id: number) => save.mutate(id) };
}

/** Scene colours for a book, and whether changes should fade (not on first paint). */
function useScene(book?: BookSummary) {
  const colors = useMemo(() => sceneColors(book?.coverPalette, book?.coverColor), [book?.coverPalette, book?.coverColor]);
  const [fade, setFade] = useState(false);
  const hasBook = !!book;
  useEffect(() => {
    if (!hasBook || fade) return;
    const t = window.setTimeout(() => setFade(true), 100);
    return () => window.clearTimeout(t);
  }, [hasBook, fade]);
  return { colors, fade };
}

/** Just the picture, for the band behind the top bar on other pages. */
export function Landscape() {
  const { book } = useFeaturedBook();
  const { colors, fade } = useScene(book);
  return (
    <div className={`vista-art ${fade ? "fade" : ""}`}>
      <Panorama colors={colors} progress={book?.progress ?? 0.5} seed={book ? book.id * 1.7 : 2.4} />
    </div>
  );
}

export function Vista() {
  const { book, others, isPending, feature } = useFeaturedBook();
  const { colors, fade } = useScene(book);
  const pct = book?.progress != null ? Math.round(book.progress * 100) : undefined;
  const date = new Date().toLocaleDateString(undefined, { weekday: "long", day: "numeric", month: "long" });

  return (
    <section className="vista">
      <div className={`vista-art ${fade ? "fade" : ""}`}>
        <Panorama colors={colors} progress={book?.progress ?? 0.5} seed={book ? book.id * 1.7 : 2.4} />
      </div>
      <div className="vista-hero">
        {book ? (
          <>
            <Link className="hero-cover" to={bookHref(book.id)} aria-label={book.title}>
              {coverSrc(book, "full") ? <img src={coverSrc(book, "full")} alt="" /> : <BookCover book={book} />}
            </Link>
            <div className="hero-text">
              <div className="kick">
                <Icon name="open" size={15} /> {greeting()} · continue reading
              </div>
              <h1>{book.title}</h1>
              <p className="by">
                {book.authors.map((a, i) => (
                  <Fragment key={a.id}>
                    {i > 0 && ", "}
                    <Link to={`/authors/${a.id}`}>{a.name}</Link>
                  </Fragment>
                ))}
                {book.series && (
                  <>
                    {" · "}
                    <Link to={`/series/${book.series.id}`}>{book.series.name}</Link>
                    {book.series.index != null && ` ${book.series.index}`}
                  </>
                )}
              </p>
              {pct != null && (
                <div className="hero-prog">
                  <span className="meter">
                    <i style={{ width: `${pct}%` }} />
                  </span>
                  {pct}%
                </div>
              )}
              <div className="hero-act">
                <OpenBook id={book.id} tint={tintOf(book)} />
              </div>
            </div>
            {others.length > 0 && (
              <div className="hero-also glass">
                <span>Also reading</span>
                {others.map((b) => (
                  <button
                    key={b.id}
                    onClick={() => feature(b.id)}
                    title={`${b.title} · ${authors(b)}${b.progress != null ? `, ${Math.round(b.progress * 100)}%` : ""}. Click to show it here.`}
                  >
                    <BookCover book={b} />
                  </button>
                ))}
              </div>
            )}
          </>
        ) : (
          <div className="hero-text">
            <div className="kick">{date}</div>
            <h1>{greeting()}.</h1>
            <p className="by">{isPending ? "\u00a0" : "Nothing on the go right now."}</p>
          </div>
        )}
      </div>
    </section>
  );
}
