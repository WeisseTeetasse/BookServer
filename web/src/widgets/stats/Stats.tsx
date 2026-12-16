import { useState, type ReactNode } from "react";
import { useReadingStats, type ReadingStats } from "../../api/home";
import { defineWidget, type WidgetProps } from "../types";
import { WidgetEmpty, WidgetHeader, WidgetLoading } from "../shared";
import { duration, shortDay } from "../shared-time";
import "./stats.css";

// Reading figures, each a tile; the person picks which ones a Stats widget
// shows. All numbers come from GET /home/stats (pages from the reading
// history: Kobo/web progress and the Hardcover journal).

const STATS = {
  ppd: "Pages per day",
  bpm: "Books per month",
  year: "This year",
  pace: "Pace against goal",
  time: "Reading time",
  rating: "Average rating",
} as const;
type StatKey = keyof typeof STATS;
const ORDER = Object.keys(STATS) as StatKey[];

type Opts = Record<StatKey, boolean>;

const fmt = (n: number) => n.toLocaleString(undefined, { maximumFractionDigits: 1 });

/** Thin bars on a baseline, one per value, with a hover label each. */
function Bars({ values, labels, ticks }: { values: number[]; labels: string[]; ticks?: string[] }) {
  const [hover, setHover] = useState<number | null>(null);
  const top = Math.max(1, ...values);
  return (
    <div className="st-bars" onPointerLeave={() => setHover(null)}>
      <div className="st-plot">
        {values.map((v, i) => (
          <span key={i} className={`st-bar ${hover === i ? "on" : ""}`} onPointerEnter={() => setHover(i)} title={labels[i]}>
            <i style={{ height: v ? `max(3px, ${(v / top) * 100}%)` : 0 }} />
          </span>
        ))}
        {hover != null && (
          <span className="st-tip" style={{ left: `${((hover + 0.5) / values.length) * 100}%` }}>
            {labels[hover]}
          </span>
        )}
      </div>
      {ticks && (
        <div className="st-ticks">
          {ticks.map((t, i) => (
            <span key={i}>{t}</span>
          ))}
        </div>
      )}
    </div>
  );
}

function Tile({ k, wide, children }: { k: StatKey; wide?: boolean; children: ReactNode }) {
  return (
    <div className={`st-tile ${wide ? "wide" : ""}`}>
      <small className="st-label">{STATS[k]}</small>
      {children}
    </div>
  );
}

const MONTH = (ym: string) => new Date(Number(ym.slice(0, 4)), Number(ym.slice(5, 7)) - 1, 1);

function tile(k: StatKey, d: ReadingStats) {
  switch (k) {
    case "ppd":
      return (
        <Tile key={k} k={k} wide>
          <b className="st-big">
            {fmt(d.pagesPerDay)} <small>pages a day, last {d.days.length} days</small>
          </b>
          <Bars values={d.days.map((x) => x.pages)} labels={d.days.map((x) => `${shortDay(x.day)}: ${x.pages} pages`)} />
        </Tile>
      );
    case "bpm": {
      const avg = d.booksPerMonth.reduce((n, m) => n + m.books, 0) / Math.max(1, d.booksPerMonth.length);
      return (
        <Tile key={k} k={k} wide>
          <b className="st-big">
            {fmt(avg)} <small>a month on average</small>
          </b>
          <Bars
            values={d.booksPerMonth.map((m) => m.books)}
            labels={d.booksPerMonth.map(
              (m) => `${MONTH(m.month).toLocaleDateString(undefined, { month: "long", year: "numeric" })}: ${m.books} book${m.books === 1 ? "" : "s"}`,
            )}
            ticks={d.booksPerMonth.map((m) => MONTH(m.month).toLocaleDateString(undefined, { month: "narrow" }))}
          />
        </Tile>
      );
    }
    case "year":
      return (
        <Tile key={k} k={k}>
          <b className="st-big">
            {d.yearBooks} <small>books in {d.year}</small>
          </b>
          <span className="st-sub">{d.yearPages.toLocaleString()} pages</span>
        </Tile>
      );
    case "pace": {
      const p = d.pace;
      if (!p)
        return (
          <Tile key={k} k={k}>
            <span className="st-sub">No current goal on Hardcover</span>
          </Tile>
        );
      const unit = p.metric === "book" ? "book" : p.metric;
      const n = Math.abs(p.ahead);
      const word = p.progress >= p.goal ? "Goal reached" : n < 0.5 ? "On pace" : p.ahead > 0 ? `${fmt(n)} ${unit}${n === 1 ? "" : "s"} ahead` : `${fmt(n)} ${unit}${n === 1 ? "" : "s"} behind`;
      return (
        <Tile key={k} k={k}>
          <b className={`st-big ${p.ahead < -0.5 ? "behind" : ""}`}>{word}</b>
          <span className="st-sub">
            {fmt(p.progress)} of {p.goal} · {fmt(p.expected)} expected by today
          </span>
        </Tile>
      );
    }
    case "time":
      return (
        <Tile key={k} k={k}>
          <b className="st-big">{d.yearMinutes ? duration(d.yearMinutes) : "–"}</b>
          <span className="st-sub">
            on the Kobo this year{d.koboMinutes ? ` · ${duration(d.koboMinutes)} in all` : ""}
          </span>
        </Tile>
      );
    case "rating":
      return (
        <Tile key={k} k={k}>
          <b className="st-big">
            {d.ratingAverage != null ? `${fmt(d.ratingAverage)} ★` : "–"}
          </b>
          <span className="st-sub">
            {d.ratingCount} rated book{d.ratingCount === 1 ? "" : "s"} finished in {d.year}
          </span>
        </Tile>
      );
  }
}

function Stats({ opts }: WidgetProps<Opts>) {
  const { data, isPending, isError } = useReadingStats(30);
  const shown = ORDER.filter((k) => opts[k]);
  return (
    <>
      <WidgetHeader icon="chart" title="Stats" />
      {isPending ? (
        <WidgetLoading />
      ) : isError || !data ? (
        <WidgetEmpty title="Stats are not available">The server could not work them out.</WidgetEmpty>
      ) : shown.length === 0 ? (
        <WidgetEmpty icon="chart" title="Nothing picked">Choose figures in this widget's settings.</WidgetEmpty>
      ) : (
        <div className="st">{shown.map((k) => tile(k, data))}</div>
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
  desc: "Pages per day, books per month, pace against your goal and more",
  icon: "chart",
  size: { w: 8, h: 4, minW: 3, minH: 2 },
  multi: true,
  defaults: { ppd: true, bpm: true, year: true, pace: true, time: false, rating: false },
  Settings: Pick,
  title: (o) => {
    const on = ORDER.filter((k) => o[k]);
    return on.length === 1 ? STATS[on[0]] : "Stats";
  },
  Component: Stats,
});
