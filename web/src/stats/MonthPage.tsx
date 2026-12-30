// A month as a calendar of covers (owner, 2026-12-30): what was read on each
// day, with pages; audiobooks on the days they were started and finished.
import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useStatsMonth, type StatsMonth } from "../api/stats";
import { Icon } from "../library/icons";
import { monthIn, useAhead } from "./ahead";
import { addDays, addMonths, count, dayOf, dayText, hours, minutes, monthName, num, short, WEEKDAYS, weekday, yearOf } from "./format";
import { Bk, byKey, Figure, Head, ListenedToggle, Loaded, Nothing, pagesText, Stars, Title } from "./parts";

export function useMonthParam(): string | undefined {
  return monthIn(useSearchParams()[0]);
}

export function MonthPage() {
  const q = useStatsMonth(useMonthParam());
  return <Loaded q={q} name="Month">{(m) => <Month key={m.month} m={m} />}</Loaded>;
}

export const monthArrows = (m: StatsMonth) => ({
  prev: m.month > m.first ? addMonths(m.month, -1) : null,
  next: m.month < m.last ? addMonths(m.month, 1) : null,
});

/** Covers on one day; the rest is in the panel. */
const SHOWN = 4;

function Month({ m }: { m: StatsMonth }) {
  const books = byKey(m.books);
  const ahead = useAhead();
  const start = `${m.month}-01`;
  // The day shown at the side: picked, else today, else the best day.
  const [picked, setPicked] = useState<string>();
  const sel = picked ?? (m.today.startsWith(m.month) ? m.today : (m.bestDay?.day ?? m.days.findLast((d) => d.books.length > 0)?.day ?? start));
  const day = m.days.find((d) => d.day === sel) ?? m.days[0];
  const top = Math.max(1, ...m.days.map((d) => d.pages));
  const name = monthName(start);
  // Before the daily logging there is only what the books' dates tell.
  const guessed = m.sum.readingDays === 0 && m.sum.estimatedPages > 0;
  const lead = weekday(start);
  const last = m.days[m.days.length - 1].day;
  const tail = 6 - weekday(last);
  const out = (d: string) => (
    <div key={d} className="sx-d out" aria-hidden="true">
      <span className="no">{dayOf(d)}</span>
    </div>
  );
  return (
    <>
      <Head small={yearOf(start)} {...monthArrows(m)}>
        {name}
      </Head>
      <nav className="sx-months sx-panel" aria-label={`Months of ${yearOf(start)}`}>
        {m.months.map((x) => {
          const inner = (
            <>
              <b>{short(monthName(`${x.month}-01`))}</b>
              <span>{x.month > m.last ? "" : count(x.books, "book")}</span>
            </>
          );
          return x.month > m.last ? (
            <span key={x.month} className="off">
              {inner}
            </span>
          ) : (
            <Link key={x.month} to={{ search: `?month=${x.month}` }} replace className={x.month === m.month ? "on" : ""} aria-current={x.month === m.month || undefined} {...ahead(`?month=${x.month}`)}>
              {inner}
            </Link>
          );
        })}
      </nav>
      <div className="sx-month">
        <div className="sx-cal">
          {WEEKDAYS.map((w) => (
            <div key={w} className="h">
              {short(w)}
            </div>
          ))}
          {Array.from({ length: lead }, (_, i) => out(addDays(start, i - lead)))}
          {m.days.map((d) => {
            const done = d.books.filter((b) => b.finished).length;
            const shown = d.books.slice(0, SHOWN);
            return d.day > m.today ? (
              out(d.day)
            ) : (
              <button
                key={d.day}
                type="button"
                className="sx-d"
                aria-pressed={d.day === sel}
                aria-label={`${dayText(d.day)}: ${count(d.pages, "page")}${d.books.length ? `, ${d.books.map((b) => books[b.key].title).join(", ")}` : ""}`}
                style={{ ["--h" as string]: `${Math.round(Math.sqrt(d.pages / top) * 85)}%` }}
                onClick={() => setPicked(d.day)}
              >
                <span className="no">{dayOf(d.day)}</span>
                {done > 0 && (
                  <span className="fin">
                    <Icon name="check" size={13} stroke={2.6} />
                    <span>Finished</span>
                  </span>
                )}
                <span className={`bks n${shown.length}`}>
                  {shown.map((b, i) => (
                    <Bk key={b.key} b={books[b.key]} plain style={{ ["--i" as string]: i, zIndex: SHOWN - i }} />
                  ))}
                </span>
                {(d.pages > 0 || d.minutes > 0) && (
                  <span className="pz">
                    {d.pages > 0 ? (
                      <>
                        <b>{d.pages}</b>
                        <span>pages</span>
                      </>
                    ) : (
                      minutes(d.minutes)
                    )}
                  </span>
                )}
              </button>
            );
          })}
          {Array.from({ length: tail }, (_, i) => out(addDays(last, i + 1)))}
        </div>
        <aside className="sx-side sx-panel">
          {guessed ? (
            <div className="sx-fg">
              <Figure v={`~${num(m.sum.estimatedPages)}`}>pages read</Figure>
              <Figure v={m.sum.books}>books finished</Figure>
            </div>
          ) : (
            <div className="sx-fg">
              <Figure v={num(m.sum.pages)}>pages read</Figure>
              <Figure v={hours(m.sum.minutes)}>on the Kobo</Figure>
              <Figure v={`${m.sum.readingDays} of ${m.daysSoFar}`}>days with reading</Figure>
              <Figure v={m.bestDay?.pages ?? 0}>{m.bestDay ? `best day, ${dayText(m.bestDay.day)}` : "best day"}</Figure>
            </div>
          )}
          {guessed && <p className="sx-k sx-est">Reading was not logged day by day yet, so the pages are estimated from start and finish dates.</p>}
          {!guessed && m.sum.estimatedPages > 0 && <p className="sx-k sx-est">Plus about {num(m.sum.estimatedPages)} pages of books finished before reading was logged day by day.</p>}
          <hr />
          <section aria-live="polite">
            <h2>
              {WEEKDAYS[weekday(day.day)]}, {dayText(day.day)}
            </h2>
            {day.books.length === 0 && <Nothing>Nothing read.</Nothing>}
            {day.books.map((x) => {
              const b = books[x.key];
              const how = x.finished && x.started ? "started and finished" : x.finished ? "finished" : x.started ? "started" : "read on";
              return (
                <div key={x.key} className="sx-row">
                  <Bk b={b} w={36} />
                  <div className="t">
                    <Title b={b} />
                    <span className="sx-k">{[b.listened ? "listened" : "", x.minutes > 0 ? minutes(x.minutes) : "", how].filter(Boolean).join(", ")}</span>
                  </div>
                  {x.pages > 0 && (
                    <em>
                      {x.pages} <small>pages</small>
                    </em>
                  )}
                </div>
              );
            })}
          </section>
          <hr />
          <section>
            <h2>{count(m.finished.length, "book")} finished</h2>
            {m.finished.map((k) => {
              const b = books[k];
              return (
                <div key={k} className="sx-row">
                  <Bk b={b} w={36} />
                  <div className="t">
                    <Title b={b} />
                    <span className="sx-k">
                      {dayOf(b.finishedAt!)} {short(name)} · {pagesText(b)}
                    </span>
                  </div>
                  <Stars value={b.rating} />
                  <ListenedToggle b={b} />
                </div>
              );
            })}
          </section>
        </aside>
      </div>
    </>
  );
}
