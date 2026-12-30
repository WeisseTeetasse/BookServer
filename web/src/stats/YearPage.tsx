// A year as a landscape: the hills are the pages of each week, and every
// finished book stands on them as a sign. All years: a tower of covers each.
import { memo, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { useStatsYear, useStatsYears, type StatsBook, type StatsYear, type StatsYears } from "../api/stats";
import { addDays, authorNames, count, daysBetween, hours, monthOf, MONTHS, num, short, title, weekday, yearOf } from "./format";
import { byKey, Bk, type Books, DayBars, Head, Loaded, useWidth, useYear, Years } from "./parts";
import { hillPath, placeSigns, type Point } from "./hills";

export function YearPage() {
  const year = useYear();
  return year === 0 ? <AllYearsPage /> : <OneYearPage year={year} />;
}

function OneYearPage({ year }: { year?: number }) {
  const q = useStatsYear(year);
  return <Loaded q={q} name="Year">{(y) => <OneYear key={y.year} y={y} />}</Loaded>;
}

function OneYear({ y }: { y: StatsYear }) {
  const done = useMemo(() => {
    const books = byKey(y.books);
    return y.finished.map((k) => books[k]);
  }, [y]);
  const best = y.months.reduce((a, m, i) => (m.pages + m.estimatedPages > y.months[a].pages + y.months[a].estimatedPages ? i : a), 0);
  const [month, setMonth] = useState(yearOf(y.today) === y.year ? monthOf(y.today) - 1 : best);
  const m = y.months[month];
  const days = y.days.filter((d) => d.day.startsWith(m.month));
  const est = m.pages === 0 && m.estimatedPages > 0; // nothing was logged
  return (
    <>
      <div className="sx-scene">
        <Head small={`${count(done.length, "book")}${y.sum.listened ? `, ${y.sum.listened} listened` : ""}`} scope={<Years years={y.years} at={y.year} all />}>
          {y.year}
        </Head>
        <Hills y={y} done={done} month={month} onMonth={setMonth} />
      </div>
      <section className="sx-open" aria-live="polite">
        <div>
          <h2>
            <Link to={`/stats?month=${m.month}`} title="Open the calendar">
              {MONTHS[month]}
            </Link>
          </h2>
          <div className="fg">
            <span>
              <b>{est ? `about ${num(m.estimatedPages)}` : num(m.pages)}</b> pages read
            </span>
            {!est && m.estimatedPages > 0 && (
              <span>
                <b>about {num(m.estimatedPages)}</b> more estimated
              </span>
            )}
            {m.minutes > 0 && (
              <span>
                <b>{hours(m.minutes)}</b> on the Kobo
              </span>
            )}
            {m.bestDay && !est && (
              <span>
                <b>{m.bestDay.pages}</b> pages on the best day
              </span>
            )}
            <span>
              <b>{m.books}</b> {m.books === 1 ? "book" : "books"} finished
            </span>
          </div>
        </div>
        <DayBars days={days} finished={(d) => done.filter((b) => b.finishedAt === d)} tall />
      </section>
      {y.sum.estimatedPages > 0 && <p className="sx-k sx-foot">Pale means estimated: for these days only the start and finish dates of the books are known, so their pages are spread evenly.</p>}
    </>
  );
}

type HillsProps = { y: StatsYear; done: StatsBook[]; month: number; onMonth: (m: number) => void };

function Hills(props: HillsProps) {
  const [ref, W] = useWidth<HTMLDivElement>(1400);
  return <div ref={ref}>{W > 0 && <Scene {...props} W={W} />}</div>;
}

function Scene({ y, done, month, onMonth, W }: HillsProps & { W: number }) {
  const H = Math.round(Math.min(560, Math.max(330, W * 0.36)));
  const GY = H - 22; // the ground
  const w = Math.min(40, Math.max(17, Math.round(W / 38)));
  const scene = useMemo(() => {
    const start = `${y.year}-01-01`;
    const pad = Math.min(40, W * 0.02) + w / 2;
    const len = y.days.length - 1;
    const x = (day: string) => pad + (daysBetween(start, day) / len) * (W - 2 * pad);
    // One point per week, in its middle.
    const first = addDays(start, -weekday(start));
    const weeks: number[] = [];
    for (const d of y.days) {
      const i = Math.floor(daysBetween(first, d.day) / 7);
      weeks[i] = (weeks[i] ?? 0) + d.pages + d.estimatedPages;
    }
    const top = Math.max(1, ...weeks);
    const pts: Point[] = weeks.map((v, i) => [x(addDays(first, i * 7 + 3)), GY - 14 - (v / top) * H * 0.3]);
    const line: Point[] = [[-60, pts[0][1] + 10], ...pts, [W + 60, pts[pts.length - 1][1] + 10]];
    const signs = placeSigns(done.map((b) => x(b.finishedAt!)), line, w);
    const cut = !y.loggedSince || y.loggedSince > `${y.year}-12-31` ? W : y.loggedSince < start ? 0 : x(y.loggedSince);
    const months = y.months.map((m, i) => ({ l: i === 0 ? 0 : x(`${m.month}-01`), r: i === 11 ? W : x(`${y.months[i + 1].month}-01`) }));
    // The months' buttons stay as wide as the panel they open below.
    const edge = W <= 600 ? 16 : Math.min(40, Math.max(20, W * 0.03));
    const tabs = months.map((m) => ({ left: Math.max(m.l, edge), width: Math.min(m.r, W - edge) - Math.max(m.l, edge) }));
    return { path: `${hillPath(line)}L${W + 60} ${GY}L-60 ${GY}Z`, signs, cut, months, tabs, over: Math.max(0, ...signs.map((s) => s.up + w * 1.5 - s.y)) };
  }, [y, done, W, H, GY, w]);
  const back = (base: number, amp: number, f: number, ph: number) => {
    let d = `M0 ${GY}`;
    for (let x = 0; x <= W + 16; x += 16) d += `L${x} ${(base - amp * (Math.abs(Math.sin(x / f + ph)) * 0.65 + Math.sin(x / (f * 0.41) + ph * 2) * 0.2 + 0.2)).toFixed(1)}`;
    return `${d}L${W + 16} ${GY}Z`;
  };
  const sel = scene.months[month];
  return (
    // Signs may stand higher than the picture (many books in one week).
    <div className="sx-hills" style={{ height: H, marginTop: Math.max(0, Math.ceil(scene.over) + 12) }}>
      <svg width={W} height={H} aria-hidden="true">
        <defs>
          <linearGradient id="sx-hill" x2="0" y2="1">
            <stop offset="0" stopColor="#5f8069" />
            <stop offset="1" stopColor="#2f4a3a" />
          </linearGradient>
          <clipPath id="sx-sel">
            <rect x={sel.l} y={0} width={sel.r - sel.l} height={H} />
          </clipPath>
          <clipPath id="sx-est">
            <rect x={0} y={0} width={scene.cut} height={H} />
          </clipPath>
        </defs>
        <circle cx={W * 0.57} cy={H * 0.42} r={H * 0.14} fill="#fbe3b8" opacity={0.7} />
        <circle cx={W * 0.57} cy={H * 0.42} r={H * 0.08} fill="#f4b968" />
        <path d={back(GY - 40, H * 0.26, 190, 0.4)} fill="#dfd2c0" opacity={0.75} />
        <path d={back(GY - 15, H * 0.17, 120, 2)} fill="#cbc9b4" opacity={0.6} />
        <path d={scene.path} fill="url(#sx-hill)" />
        <path d={scene.path} fill="#dfe3d2" opacity={0.5} clipPath="url(#sx-est)" />
        <path d={scene.path} fill="#c2562b" opacity={0.78} clipPath="url(#sx-sel)" />
        <rect y={GY} width={W} height={H - GY} fill="#c9d5cb" />
      </svg>
      {scene.signs.map((s, i) => (
        <span key={done[i].key} className="sx-sign" style={{ left: s.x, top: s.y - s.up - w * 1.5, zIndex: 3 }}>
          <Bk b={done[i]} w={w} many note={`finished ${Number(done[i].finishedAt!.slice(8))} ${MONTHS[monthOf(done[i].finishedAt!) - 1]}`} />
        </span>
      ))}
      {scene.signs.map((s, i) => (
        <i key={done[i].key} className="sx-pole" style={{ left: s.x, top: s.y - s.up, height: s.up + 3 }} />
      ))}
      <div className="sx-shore">
        {y.months.map((m, i) => (
          <button key={m.month} type="button" aria-pressed={i === month} aria-label={`${MONTHS[i]}, ${count(m.books, "book")}`} style={scene.tabs[i]} onClick={() => onMonth(i)}>
            {W < 620 ? MONTHS[i][0] : short(MONTHS[i])}
            <span>{W < 900 ? m.books : count(m.books, "book")}</span>
          </button>
        ))}
      </div>
    </div>
  );
}

// ---- all years ----

function AllYearsPage() {
  const q = useStatsYears();
  return <Loaded q={q} name="All years">{(a) => <AllYears a={a} />}</Loaded>;
}

/** A year's covers. Picking another year leaves all of them as they are. */
const Tower = memo(function Tower({ finished, books }: { finished: string[]; books: Books }) {
  return (
    <span className="tw">
      {finished.map((k) => (
        <Bk key={k} b={books[k]} plain many w={21} />
      ))}
    </span>
  );
});

function AllYears({ a }: { a: StatsYears }) {
  const books = useMemo(() => byKey(a.books), [a]);
  const [sel, setSel] = useState(() => a.years.reduce((x, y) => (y.finished.length > x.finished.length ? y : x), a.years[0]).year);
  const y = a.years.find((x) => x.year === sel) ?? a.years[a.years.length - 1];
  const list = y.finished.map((k) => books[k]);
  // Narrow windows scroll the years sideways; begin at the latest one.
  const strip = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (strip.current) strip.current.scrollLeft = strip.current.scrollWidth;
  }, []);
  return (
    <>
      <Head small={`${count(a.books.length, "book")}, ${count(a.pages, "page")}`} scope={<Years years={a.scopes} at={0} all />}>
        All years
      </Head>
      <div className="sx-towers" ref={strip} style={{ ["--n" as string]: a.years.length }}>
        {a.years.map((x) => (
          <button key={x.year} type="button" aria-pressed={x.year === y.year} aria-label={`${x.year}, ${count(x.finished.length, "book")}`} onClick={() => setSel(x.year)}>
            <span className="n">{x.finished.length || ""}</span>
            <Tower finished={x.finished} books={books} />
            <span className="f">
              <b>{x.year}</b>
              <span className="sx-k">{num(x.pages)} p</span>
            </span>
          </button>
        ))}
      </div>
      <section className="sx-open sx-year" aria-live="polite">
        <div>
          <h2>
            <Link to={`/stats/year?year=${y.year}`}>{y.year}</Link>
          </h2>
          <dl>
            <div>
              <dt>Finished</dt>
              <dd>
                {count(list.length, "book")}
                {y.listened > 0 && `, ${y.listened} listened`}
                {y.ratingAverage !== undefined && `, ${y.ratingAverage.toFixed(1)} stars on average`}
              </dd>
            </div>
            {y.longest && (
              <div>
                <dt>Longest book</dt>
                <dd>
                  {title(books[y.longest].title)}, {num(books[y.longest].pages!)} pages
                </dd>
              </div>
            )}
            {y.topAuthor && y.topAuthor.finished.length > 1 && (
              <div>
                <dt>Most read author</dt>
                <dd>
                  {authorNames([y.topAuthor.name])}, {count(y.topAuthor.finished.length, "book")}
                </dd>
              </div>
            )}
          </dl>
        </div>
        <div className="sx-stacks">
          {MONTHS.map((name, i) => {
            const f = list.filter((b) => monthOf(b.finishedAt!) === i + 1);
            return (
              <div key={name}>
                <span className="pile" style={{ ["--k" as string]: f.length }}>
                  {f.map((b, j) => (
                    <Bk key={b.key} b={b} style={{ ["--j" as string]: j, zIndex: j }} />
                  ))}
                </span>
                <b>{short(name)}</b>
                <span className="sx-k">{f.length || ""}</span>
              </div>
            );
          })}
        </div>
      </section>
      {a.undated > 0 && <p className="sx-k sx-foot">{count(a.undated, "more read book")} without a finish date.</p>}
    </>
  );
}
