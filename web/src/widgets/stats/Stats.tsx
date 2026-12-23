import { useLayoutEffect, useRef, useState, type PointerEvent, type ReactNode } from "react";
import { useReadingStats, type HardcoverGoal, type ReadingStats } from "../../api/home";
import { defineWidget, ROW_SPAN, type WidgetProps } from "../types";
import { WidgetEmpty, WidgetHeader, WidgetLoading, WidgetError } from "../shared";
import { duration, shortDay } from "../shared-time";
import "./stats.css";

// Reading figures, each a tile; the person picks which ones a Stats widget
// shows. All numbers come from GET /home/stats (pages from the reading
// history: Kobo progress and the Hardcover journal).
//
// Every tile has one skeleton, so charts line up across the widget: a label
// row, a figure row, then the visual in all the space that is left.

const STATS = {
  ppd: "Pages per day",
  bpm: "Books per month",
  pace: "Pace against goal",
  time: "Reading time",
  finish: "Finish time",
  author: "Top author",
  year: "This year",
  rating: "Average rating",
} as const;
type StatKey = keyof typeof STATS;
const ORDER = Object.keys(STATS) as StatKey[];
const WIDE: StatKey[] = ["ppd", "bpm"];

type Opts = Record<StatKey, boolean>;

const fmt = (n: number) => n.toLocaleString(undefined, { maximumFractionDigits: 1 });
const count = (n: number, one: string) => `${fmt(n)} ${one}${n === 1 ? "" : "s"}`;

/** What the hover label of a bar, ring or row says: the number, then what it is. */
interface Tip {
  num: string;
  text: string;
}
const tipAttrs = (t: Tip) => ({ "data-tip": t.num, "data-tip-text": t.text });

/** The label over the hovered mark, kept inside its tile. */
function TipLabel({ tip, mark }: { tip: Tip; mark: Element }) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    const tile = el?.parentElement;
    if (!el || !tile) return;
    const t = tile.getBoundingClientRect();
    const m = mark.getBoundingClientRect();
    // A bar's label sits on the bar itself; its hover area is the whole column.
    const bar = mark.querySelector(":scope > i")?.getBoundingClientRect();
    const half = el.offsetWidth / 2;
    const mid = m.left + m.width / 2 - t.left;
    const x = Math.max(half + 4, Math.min(t.width - half - 4, mid));
    el.style.left = `${x}px`;
    el.style.top = `${Math.max(el.offsetHeight + 4, (bar?.height ? bar.top : m.top) - t.top - 6)}px`;
    el.style.setProperty("--arrow", `${Math.max(8, Math.min(2 * half - 8, half + mid - x))}px`);
  });
  return (
    <div className="st-tip" role="tooltip" ref={ref}>
      <b>{tip.num}</b> {tip.text}
    </div>
  );
}

function Tile({ k, more, figure, small, behind, children }: { k: StatKey; more: boolean; figure: string; small?: ReactNode; behind?: boolean; children?: ReactNode }) {
  const [hover, setHover] = useState<Element | null>(null);
  const over = (e: PointerEvent) => setHover((e.target as Element).closest("[data-tip]"));
  const num = hover?.getAttribute("data-tip");
  return (
    <div className={`st-tile ${WIDE.includes(k) ? "wide" : ""} ${more ? "st-more" : ""}`} data-stat={k} onPointerOver={over} onPointerLeave={() => setHover(null)}>
      <small className="st-label">{STATS[k]}</small>
      <div className={`st-fig ${behind ? "behind" : ""}`}>
        <b title={figure}>{figure}</b>
        {small && <small>{small}</small>}
      </div>
      {children}
      {hover && num && <TipLabel mark={hover} tip={{ num, text: hover.getAttribute("data-tip-text") ?? "" }} />}
    </div>
  );
}

interface Bar extends Tip {
  value: number;
  tick: string;
}

/** Bars on a baseline over a row of ticks. The other bars fade while one is hovered (CSS). */
function Bars({ label, bars }: { label: string; bars: Bar[] }) {
  const top = Math.max(1, ...bars.map((b) => b.value));
  return (
    <div className="st-bars" role="img" aria-label={label}>
      <div className="st-plot">
        {bars.map((b, i) => (
          <span key={i} className="st-bar" {...tipAttrs(b)}>
            <i style={{ height: b.value ? `max(3px, ${(b.value / top) * 100}%)` : 0 }} />
          </span>
        ))}
      </div>
      <div className="st-ticks">
        {bars.map((b, i) => (
          <span key={i}>{b.tick}</span>
        ))}
      </div>
    </div>
  );
}

const MONTH = (ym: string) => new Date(Number(ym.slice(0, 4)), Number(ym.slice(5, 7)) - 1, 1);
const monthTick = (ym: string) => MONTH(ym).toLocaleDateString(undefined, { month: "narrow" });
const inMonth = (ym: string) => `in ${MONTH(ym).toLocaleDateString(undefined, { month: "long" })}`;
const DAY = (d: string) => new Date(Number(d.slice(0, 4)), Number(d.slice(5, 7)) - 1, Number(d.slice(8, 10)));

/** A date under every 7th day; the month only where it starts or changes. */
function dayTick(day: string, i: number) {
  if (i % 7) return "";
  return i === 0 || DAY(day).getDate() <= 7 ? shortDay(day) : String(DAY(day).getDate());
}

/** "1w", "2w" … under the finish time bars; the open end is "more". */
const weeks = (days: number) => Math.round(days / 7);
function bucketText(b: ReadingStats["finishTime"]["buckets"][number]) {
  if (b.maxDays == null) return `took over ${weeks(b.minDays - 1)} weeks`;
  const to = weeks(b.maxDays);
  return b.minDays <= 1 ? `took up to ${to === 1 ? "a week" : `${to} weeks`}` : `took ${weeks(b.minDays - 1)} to ${to} weeks`;
}

/** Progress as a ring, with the stretch still missing to an even pace and a tick where that pace is today. */
function PaceRing({ g }: { g: HardcoverGoal }) {
  const r = 40;
  const c = 2 * Math.PI * r;
  const part = (n: number) => (g.goal ? Math.min(Math.max(n / g.goal, 0), 1) : 0);
  const done = part(g.progress);
  const due = part(g.expected);
  const num = fmt(g.progress);
  return (
    <svg className="st-ring" viewBox="0 0 100 100" aria-hidden="true" {...tipAttrs({ num: `${num} of ${fmt(g.goal)}`, text: `${fmt(g.expected)} due by today` })}>
      <circle cx="50" cy="50" r={r} className="track" />
      <g transform="rotate(-90 50 50)">
        {due > done && <circle cx="50" cy="50" r={r} className="gap" strokeDasharray={`${c * due} ${c}`} />}
        {done > 0 && <circle cx="50" cy="50" r={r} className="done" strokeDasharray={`${c * done} ${c}`} />}
        <line x1={50 + r - 8} y1="50" x2={50 + r + 8} y2="50" className="due" transform={`rotate(${due * 360} 50 50)`} />
      </g>
      {/* Only the number, as big as the hole takes: the goal is in the figure row above. */}
      <text x="50" y="50" dy="0.35em" className="st-ring-num" fontSize={num.length <= 2 ? 38 : num.length === 3 ? 31 : 22}>
        {num}
      </text>
    </svg>
  );
}

function pace(g: HardcoverGoal) {
  const n = Math.abs(g.ahead);
  if (g.progress >= g.goal) return "Goal reached";
  if (n < 0.5) return "On pace";
  return `${fmt(n)} ${g.ahead > 0 ? "ahead" : "behind"}`;
}

function tile(k: StatKey, d: ReadingStats, more: boolean) {
  switch (k) {
    case "ppd":
      return (
        <Tile key={k} k={k} more={more} figure={fmt(d.pagesPerDay)} small={`a day, last ${d.days.length} days`}>
          <Bars
            label={`Pages read on each of the last ${d.days.length} days`}
            bars={d.days.map((x, i) => ({
              value: x.pages,
              tick: dayTick(x.day, i),
              num: count(x.pages, "page"),
              text: DAY(x.day).toLocaleDateString(undefined, { weekday: "short", day: "numeric", month: "short" }),
            }))}
          />
        </Tile>
      );
    case "bpm": {
      const avg = d.booksPerMonth.reduce((n, m) => n + m.books, 0) / Math.max(1, d.booksPerMonth.length);
      return (
        <Tile key={k} k={k} more={more} figure={fmt(avg)} small="a month on average">
          <Bars
            label="Books finished in each of the last 12 months"
            bars={d.booksPerMonth.map((m) => ({ value: m.books, tick: monthTick(m.month), num: count(m.books, "book"), text: inMonth(m.month) }))}
          />
        </Tile>
      );
    }
    case "pace": {
      const g = d.pace;
      if (!g) return <Tile key={k} k={k} more={more} figure="–" small="no current goal on Hardcover" />;
      const behind = g.ahead < -0.5 && g.progress < g.goal;
      return (
        <Tile key={k} k={k} more={more} figure={pace(g)} small={`${fmt(g.progress)} of ${fmt(g.goal)}`} behind={behind}>
          <div className="st-pace">
            <PaceRing g={g} />
            <dl>
              <div>
                <dt>To go</dt>
                <dd>{fmt(Math.max(g.goal - g.progress, 0))}</dd>
              </div>
              <div>
                <dt>Days left</dt>
                <dd>{g.daysLeft}</dd>
              </div>
              <div className={behind ? "behind" : ""}>
                <dt>Due by today</dt>
                <dd>{fmt(g.expected)}</dd>
              </div>
            </dl>
          </div>
        </Tile>
      );
    }
    case "time": {
      const year = d.yearMinutes < 60 ? `${d.yearMinutes} min` : `${fmt(Math.round(d.yearMinutes / 60))} h`;
      return (
        <Tile
          key={k}
          k={k}
          more={more}
          figure={d.yearMinutes ? duration(Math.max(1, Math.round(d.minutesPerDay))) : "–"}
          small={
            d.yearMinutes ? (
              <>
                a day · {year}
                <span className="st-roomy"> this year</span>
              </>
            ) : (
              "nothing from the Kobo yet"
            )
          }
        >
          <Bars
            label={`Reading time in each month of ${d.year}`}
            bars={d.minutesPerMonth.map((m) => ({ value: m.minutes, tick: monthTick(m.month), num: duration(m.minutes), text: inMonth(m.month) }))}
          />
        </Tile>
      );
    }
    case "finish": {
      const f = d.finishTime;
      return (
        <Tile
          key={k}
          k={k}
          more={more}
          figure={f.averageDays != null ? count(Math.round(f.averageDays), "day") : "–"}
          small={f.fastestDays != null ? `per book · fastest ${f.fastestDays}` : `no finished books with dates in ${d.year}`}
        >
          <Bars
            label={`How long the books finished in ${d.year} took`}
            bars={f.buckets.map((b) => ({
              value: b.books,
              tick: b.maxDays == null ? "more" : `${weeks(b.maxDays)}w`,
              num: count(b.books, "book"),
              text: bucketText(b),
            }))}
          />
        </Tile>
      );
    }
    case "author": {
      const first = d.topAuthors[0];
      if (!first) return <Tile key={k} k={k} more={more} figure="–" small={`no finished books in ${d.year}`} />;
      return (
        <Tile key={k} k={k} more={more} figure={first.name} small={count(first.books, "book")}>
          <ol className="st-authors">
            {d.topAuthors.map((a) => (
              <li key={a.name} {...tipAttrs({ num: count(a.books, "book"), text: `${a.name}, ${count(a.pages, "page")}` })}>
                <span>{a.name}</span>
                <span className="st-track">
                  <u style={{ width: `${(a.books / first.books) * 100}%` }} />
                </span>
                <span>{a.books}</span>
              </li>
            ))}
          </ol>
        </Tile>
      );
    }
    case "year":
      return <Tile key={k} k={k} more={more} figure={fmt(d.yearBooks)} small={`books in ${d.year} · ${fmt(d.yearPages)} pages`} />;
    case "rating":
      return (
        <Tile
          key={k}
          k={k}
          more={more}
          figure={d.ratingAverage != null ? `${fmt(d.ratingAverage)} ★` : "–"}
          small={`${d.ratingCount} rated book${d.ratingCount === 1 ? "" : "s"} read in ${d.year}`}
        />
      );
  }
}

/** One row for up to four tiles' width (a wide tile counts twice), else two rows of about the same width. */
function rowsOf(shown: StatKey[]): StatKey[][] {
  const width = (ks: StatKey[]) => ks.reduce((n, k) => n + (WIDE.includes(k) ? 2 : 1), 0);
  const all = width(shown);
  if (all <= 4) return [shown];
  let cut = 1;
  while (width(shown.slice(0, cut)) < all / 2) cut++;
  return [shown.slice(0, cut), shown.slice(cut)];
}

/** One row tall and under 780 px inside, the widget shows this many tiles, two by two; the rest are hidden (CSS, .st-more). */
const SMALL_MAX = 4;

/** Grid rows for all tiles two by two: 4 (one widget row) hold two lines of them, each further line needs about 1.5. */
const stackedRows = (tiles: number) => Math.ceil(ROW_SPAN + Math.max(0, Math.ceil(tiles / 2) - 2) * 1.5);

/** Width at which the two rows show six tiles with no text cut off (measured in WebKit: 860 still cuts some). */
const FULL_WIDTH = 880;

function Stats({ opts, size }: WidgetProps<Opts>) {
  const q = useReadingStats(30);
  const { data, isPending } = q;
  const shown = ORDER.filter((k) => opts[k]);
  // Given more than one row (narrowRows below), every tile is shown, two by two.
  const stacked = size.h > ROW_SPAN;
  const max = stacked ? shown.length : SMALL_MAX;
  return (
    <>
      <WidgetHeader icon="chart" title="Stats" />
      {isPending ? (
        <WidgetLoading />
      ) : !data ? (
        <WidgetError onRetry={q.refetch}>The server could not work out your stats.</WidgetError>
      ) : shown.length === 0 ? (
        <WidgetEmpty icon="chart" title="Nothing picked">Choose figures in this widget's settings.</WidgetEmpty>
      ) : (
        <div className={`st ${stacked ? "stacked" : ""} ${shown.length <= max && shown.length % 2 ? "odd" : ""}`}>
          {rowsOf(shown).map((row, i) => (
            <div key={i} className="st-row">
              {row.map((k) => tile(k, data, shown.indexOf(k) >= max))}
            </div>
          ))}
        </div>
      )}
    </>
  );
}

function Pick({ opts, setOpts }: { opts: Opts; setOpts: (p: Partial<Opts>) => void }) {
  return (
    <div className="st-pick">
      Show
      {ORDER.map((k) => (
        <label key={k} className="st-check">
          <input type="checkbox" checked={!!opts[k]} onChange={(e) => setOpts({ [k]: e.target.checked } as Partial<Opts>)} />
          {STATS[k]}
        </label>
      ))}
    </div>
  );
}

export default defineWidget<Opts>({
  type: "stats",
  name: "Stats",
  desc: "Pages per day, books per month, pace against your goal, reading time, top author and more",
  icon: "chart",
  size: { w: 8, h: 4 },
  // Up to four tiles are all shown in the small layout; more need the two rows.
  minWidth: (o) => (ORDER.filter((k) => o[k]).length > SMALL_MAX ? FULL_WIDTH : 0),
  narrowRows: (o) => stackedRows(ORDER.filter((k) => o[k]).length),
  multi: true,
  defaults: { ppd: true, bpm: true, pace: true, time: true, finish: true, author: true, year: false, rating: false },
  Settings: Pick,
  title: (o) => {
    const on = ORDER.filter((k) => o[k]);
    return on.length === 1 ? STATS[on[0]] : "Stats";
  },
  Component: Stats,
});
