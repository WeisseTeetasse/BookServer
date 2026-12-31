// "Looking back" on a Read book's page (design S31 "Cream", owner,
// 2026-12-31): the highlights in large type, four figures of the read and its
// days as bars along the bottom edge, in the cover's strongest colour. Plain
// colours only, no blur. The server works everything out (`lookBack` in GET
// /books/{id}/stats); a book without highlights shows the figures in one row,
// one without logged days only its highlights, one without either nothing.
import { memo, useEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { fmtDay, fmtDayLong, fmtMinutes, type BookStats } from "../api/bookpage";
import { placeLabel, type Highlight } from "../api/highlights";
import { barsOf, barLabel, chapterName, type Bar } from "./lookBars";
import "./lookback.css";

/** So many highlights are shown in the card, one at a time; a book with more keeps its list on the page. */
export const CARD_QUOTES = 7;

export function LookBack({ stats: s, quotes }: { stats: BookStats; quotes: Highlight[] }) {
  const lb = s.lookBack;
  const [picked, setPicked] = useState(0);
  const shown = quotes.slice(0, CARD_QUOTES);
  const on = Math.min(picked, shown.length - 1); // one may have been deleted meanwhile
  if (!lb && quotes.length === 0) return null;
  return (
    <section className="bp-sec lb" style={s.accent ? ({ "--lb-hi": s.accent } as CSSProperties) : undefined}>
      <div className="bp-lbl">
        Looking back
        {shown.length > 1 && (
          <span className="lb-dots">
            {shown.map((h, i) => (
              <button key={h.id} type="button" className={i === on ? "on" : ""} aria-label={`Highlight ${i + 1} of ${shown.length}`} aria-current={i === on} onClick={() => setPicked(i)} />
            ))}
          </span>
        )}
      </div>
      <div className={`lb-box ${quotes.length ? "" : "noq"} ${lb ? "" : "nodays"}`}>
        <div className="lb-top">
          {shown.length > 0 && <Quotes quotes={shown} on={on} />}
          {lb && <Figures s={s} lb={lb} />}
        </div>
        {lb && s.startedAt && s.finishedAt && <Days lb={lb} from={s.startedAt} to={s.finishedAt} />}
      </div>
    </section>
  );
}

function Quotes({ quotes, on }: { quotes: Highlight[]; on: number }) {
  return (
    <div className="lb-quotes">
      {/* All in one grid cell: the card keeps its height when another one shows. */}
      <div className="lb-stack">
        {quotes.map((h, i) => {
          const text = (h.text || h.note || "").replace(/^[.,;:\s]+/, "");
          const size = text.length > 520 ? "xs" : text.length > 260 ? "s" : "";
          return (
            <figure key={h.id} className={i === on ? "on" : ""} aria-hidden={i !== on}>
              <blockquote className={size}>{text}</blockquote>
              {h.text && h.note && <p className="lb-note">{h.note}</p>}
              <figcaption>{[placeLabel(h).replace(/^p\. ~?/, "Page "), h.chapterTitle && chapterName(h.chapterTitle), fmtDayLong(h.createdAt)].filter(Boolean).join(" · ")}</figcaption>
            </figure>
          );
        })}
      </div>
    </div>
  );
}

function Figures({ s, lb }: { s: BookStats; lb: NonNullable<BookStats["lookBack"]> }) {
  const { longestDay: long, fastestDay: fast, longestRun: run } = lb;
  const pages = (n: number) => (n > 0 ? `, ${n} ${n === 1 ? "page" : "pages"}` : "");
  return (
    <div className="lb-figs">
      <Fig hi label="Longest day" sub={`${fmtDayLong(long.day)}${lb.timed ? pages(long.pages) : ""}`}>
        {lb.timed ? fmtMinutes(long.minutes) : <Unit n={long.pages} unit="pages" />}
      </Fig>
      {!lb.timed && (
        <Fig label="Read on" sub={`of ${s.days} days`}>
          <Unit n={lb.days.length} unit="days" />
        </Fig>
      )}
      {fast && (
        <Fig label="Fastest day" sub={`${fmtDayLong(fast.day)}${pages(fast.pages)}`}>
          <Unit n={lb.pagesPerHour!} unit="pages/h" />
        </Fig>
      )}
      {run && (
        <Fig label="Longest run" sub={`${fmtDay(run.from)} to ${fmtDay(run.to)}`}>
          <Unit n={run.days} unit="days in a row" />
        </Fig>
      )}
      {lb.speed && <Speed v={lb.speed} />}
    </div>
  );
}

/** This near to the usual speed is the usual speed. */
const SAME_SPEED = 5;

function Speed({ v }: { v: NonNullable<NonNullable<BookStats["lookBack"]>["speed"]> }) {
  const unit = v.pagesPer === "hour" ? "pages/h" : "pages a day";
  const same = Math.abs(v.percent) <= SAME_SPEED;
  return (
    <Fig label="Speed" sub={`${Math.round(v.speed)} ${unit}, usually ${Math.round(v.usual)}`}>
      {same ? "As usual" : <Unit n={`${Math.abs(v.percent)}%`} unit={v.percent > 0 ? "faster" : "slower"} />}
    </Fig>
  );
}

const Unit = ({ n, unit }: { n: number | string; unit: string }) => (
  <>
    {n}
    <small>{unit}</small>
  </>
);

function Fig({ label, sub, hi, children }: { label: string; sub: string; hi?: boolean; children: ReactNode }) {
  return (
    <div className={`lb-fig ${hi ? "hi" : ""}`}>
      <span>{label}</span>
      <b>{children}</b>
      <em>{sub}</em>
    </div>
  );
}

/** The bars. The mouse, a finger or the arrow keys pick one and its figures show above it. */
function Days({ lb, from, to }: { lb: NonNullable<BookStats["lookBack"]>; from: string; to: string }) {
  const bars = useMemo(() => barsOf(lb, from, to), [lb, from, to]);
  const box = useRef<HTMLDivElement>(null);
  const [on, setOn] = useState<number>();
  // A tapped day stays until something else is touched.
  useEffect(() => {
    if (on === undefined) return;
    const away = (e: Event) => {
      if (!box.current?.contains(e.target as Node)) setOn(undefined);
    };
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [on]);

  const pick = (e: MouseEvent) => {
    const i = (e.target as HTMLElement).closest<HTMLElement>("[data-i]")?.dataset.i;
    if (i !== undefined) setOn(Number(i));
  };
  const keys = (e: KeyboardEvent) => {
    const last = bars.length - 1;
    const next = { ArrowLeft: Math.max((on ?? bars.length) - 1, 0), ArrowRight: Math.min((on ?? -1) + 1, last), Home: 0, End: last, Escape: undefined };
    if (!(e.key in next)) return;
    e.preventDefault();
    setOn(next[e.key as keyof typeof next]);
  };
  const b = on === undefined ? undefined : bars[on];
  return (
    <div
      ref={box}
      className="lb-days"
      role="group"
      tabIndex={0}
      aria-label="The days of this read; arrow keys go through them"
      onPointerOver={(e) => e.pointerType === "mouse" && pick(e)}
      onPointerLeave={(e) => e.pointerType === "mouse" && setOn(undefined)}
      onClick={pick}
      onKeyDown={keys}
      onBlur={() => setOn(undefined)}
    >
      <Bars bars={bars} />
      <div className="lb-tipline" aria-live="polite">
        {b && <Tip b={b} timed={lb.timed} at={(on! + 0.5) / bars.length} bars={bars.length} />}
      </div>
    </div>
  );
}

/** Kept apart, so that picking a day draws the tip only. */
const Bars = memo(function Bars({ bars }: { bars: Bar[] }) {
  return (
    <div className={`lb-bars ${bars.length > 45 ? "many" : ""}`} aria-hidden>
      {bars.map((b, i) => (
        <i key={b.from} data-i={i} className={b.longest ? "on" : ""}>
          <u style={{ height: `${b.height}%` }} />
        </i>
      ))}
    </div>
  );
});

function Tip({ b, timed, at, bars }: { b: Bar; timed: boolean; at: number; bars: number }) {
  // Above its bar, and never over the card's edge: near an end it leans inwards.
  return (
    <div className="lb-tip" style={{ "--at": at, "--n": bars, bottom: `calc(${b.height}% + 9px)` } as CSSProperties}>
      <b>{b.from === b.to ? fmtDayLong(b.from) : `${fmtDay(b.from)} to ${fmtDay(b.to)}`}</b>
      <span>{barLabel(b, timed)}</span>
    </div>
  );
}
