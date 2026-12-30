// When and how fast the owner reads.
import { Link } from "react-router";
import { useStatsHabits, type StatsHabits } from "../api/stats";
import { addDays, count, dayText, hours, minutes, MONTHS, num, percent, short, WEEKDAYS, weekday, yearOf } from "./format";
import { byKey, Bk, Card, Figure, Head, Loaded, Nothing, useYear, Years } from "./parts";

export function HabitsPage() {
  const q = useStatsHabits(useYear());
  return <Loaded q={q} name="Habits">{(h) => <Habits h={h} />}</Loaded>;
}

const PARTS = ["night", "early morning", "morning", "midday", "afternoon", "evening", "late evening"] as const;

/** The part of the day three hours from `from` belong to. */
export function partOfDay(from: number): (typeof PARTS)[number] {
  const mid = (from + 1.5) % 24;
  return mid < 5 ? "night" : mid < 8 ? "early morning" : mid < 11 ? "morning" : mid < 14 ? "midday" : mid < 18 ? "afternoon" : mid < 21.5 ? "evening" : "late evening";
}
const clock = (h: number) => (h % 24 === 0 ? "midnight" : `${h % 24}:00`);
const article = (s: string) => (/^[aeiou]/.test(s) ? "an" : "a");

function Habits({ h }: { h: StatsHabits }) {
  const books = byKey(h.books);
  const s = h.sittings;
  const past = h.year > 0 && h.year < yearOf(h.today);
  const wmax = Math.max(...h.weekdays);
  const wbest = h.weekdays.indexOf(wmax);
  const vmax = Math.max(1, ...h.speeds.map((x) => x.pagesPerHour));
  return (
    <>
      <Head scope={<Years years={h.years} at={h.year} all />}>Habits</Head>
      <div className="sx-habits">
        {s ? (
          <Card
            title={`You are ${article(partOfDay(s.bestFrom))} ${partOfDay(s.bestFrom)} reader`}
            sub={`${percent(s.bestShare)} of your ${hours(s.hours.reduce((a, b) => a + b, 0))} on the Kobo fall between ${clock(s.bestFrom)} and ${clock(s.bestFrom + 3)}. Share of reading time by hour of the day, ${dayText(s.from)} to ${dayText(s.to)}${yearOf(s.from) === yearOf(s.to) ? "" : ` ${yearOf(s.to)}`}.`}
          >
            <Hours s={s} />
          </Card>
        ) : (
          <Card title="When you read" sub="Reading time by hour of the day.">
            <Nothing>
              The Kobo does not send the times of day with its sync. Upload its <code>KoboReader.sqlite</code> under <Link to="/settings/kobo">Settings, Kobo</Link>, and they appear here.
            </Nothing>
          </Card>
        )}
        <Card title={wmax > 0 ? `${WEEKDAYS[wbest]} is your best day` : "Your week"} sub="Average minutes on the Kobo per weekday.">
          {wmax > 0 ? (
            <div className="sx-week">
              {h.weekdays.map((v, i) => (
                <div key={i} className={i === wbest ? "on" : ""}>
                  <span>{WEEKDAYS[i]}</span>
                  <i style={{ width: `${(v / wmax) * 100}%` }} />
                  <span>{Math.round(v)} min</span>
                </div>
              ))}
            </div>
          ) : (
            <Nothing>No reading time from the Kobo in this period.</Nothing>
          )}
        </Card>
        <Card title={past ? `At most ${count(h.longestStreak, "day")} in a row` : `${count(h.currentStreak, "day")} in a row`} sub={since(h)}>
          <div className="sx-figs">
            {!past && <Figure v={h.longestStreak}>longest streak</Figure>}
            <Figure v={num(h.readingDays)}>{h.year ? `reading days in ${h.year}` : "reading days"}</Figure>
            {s && <Figure v={minutes(s.longestMinutes)}>longest sitting, {dayText(s.longestDay)}</Figure>}
          </div>
          {h.year ? <Heat h={h} /> : <ByYear h={h} />}
        </Card>
        <Card title={h.pagesPerHour > 0 ? `${Math.round(h.pagesPerHour)} pages an hour` : "Your speed"} sub="Your reading speed in the books you read on the Kobo.">
          {h.speeds.length > 0 ? (
            <div className="sx-speed">
              {h.speeds.map((x) => (
                <div key={x.key}>
                  {Math.round(x.pagesPerHour)}
                  <i style={{ height: Math.round((x.pagesPerHour / vmax) * 92) }} />
                  <Bk b={books[x.key]} note={`${Math.round(x.pagesPerHour)} pages an hour`} />
                </div>
              ))}
            </div>
          ) : (
            <Nothing>Not enough reading with both pages and time yet.</Nothing>
          )}
        </Card>
      </div>
    </>
  );
}

function since(h: StatsHabits): string {
  const from = h.loggedSince;
  if (!from) return "Every day with reading.";
  if (h.year && yearOf(from) > h.year) return `Every day with reading. Reading was not logged daily until ${dayText(from)} ${yearOf(from)}, so most days stay empty.`;
  if (h.year && yearOf(from) === h.year && !from.endsWith("-01-01")) return `Every day with reading. Daily pages start on ${dayText(from)}, so the time before stays empty.`;
  return "Every day with reading.";
}

/** From noon to noon, so that a late evening stays in one piece. */
function Hours({ s }: { s: NonNullable<StatsHabits["sittings"]> }) {
  const total = Math.max(1, s.hours.reduce((a, b) => a + b, 0));
  const top = Math.max(1, ...s.hours);
  return (
    <div className="sx-hours">
      {Array.from({ length: 24 }, (_, i) => (i + 12) % 24).map((h) => {
        const on = (h - s.bestFrom + 24) % 24 < 3;
        return (
          <div key={h} className={on ? "on" : ""} title={`${h}:00 to ${(h + 1) % 24}:00: ${minutes(s.hours[h])}`}>
            {s.hours[h] / total > 0.045 && <b>{percent(s.hours[h] / total)}</b>}
            <i style={{ height: `${(s.hours[h] / top) * 78}%` }} />
            <span>{h}</span>
          </div>
        );
      })}
    </div>
  );
}

/** Every day of the year, a column per week. */
function Heat({ h }: { h: StatsHabits }) {
  const start = `${h.year}-01-01`;
  const lead = weekday(start);
  const known = new Map(h.days.map((d) => [d.day, d]));
  const len = yearOf(addDays(start, 365)) === h.year ? 366 : 365;
  // A long day of this reader is full colour, not the one record day.
  const pages = h.days.map((d) => d.pages).filter((p) => p > 0).sort((a, b) => a - b);
  const full = Math.max(1, pages[Math.floor(pages.length * 0.95)] ?? 1);
  return (
    <div className="sx-heat">
      <div className="days">
        {Array.from({ length: lead }, (_, i) => (
          <i key={-i - 1} className="none" />
        ))}
        {Array.from({ length: len }, (_, i) => {
          const day = addDays(start, i);
          const d = known.get(day);
          const open = !d || (h.loggedSince !== undefined && day < h.loggedSince && !d.pages && !d.minutes);
          const heat = d && (d.pages || d.minutes) ? Math.round(18 + Math.sqrt(Math.min(1, d.pages / full)) * 82) : 0;
          return <i key={day} className={open ? "no" : ""} style={{ ["--h" as string]: `${heat}%` }} title={d && !open ? `${dayText(day)}: ${count(d.pages, "page")}${d.minutes ? `, ${minutes(d.minutes)}` : ""}` : undefined} />;
        })}
      </div>
      <div className="mt">
        {MONTHS.map((m) => (
          <span key={m}>{short(m)}</span>
        ))}
      </div>
    </div>
  );
}

function ByYear({ h }: { h: StatsHabits }) {
  const top = Math.max(1, ...h.byYear.map((y) => y.readingDays));
  return (
    <div className="sx-week">
      {h.byYear.map((y) => (
        <div key={y.year}>
          <span>{y.year}</span>
          <i style={{ width: `${(y.readingDays / top) * 100}%` }} title={`${count(y.pages, "page")}, ${hours(y.minutes)}`} />
          <span>{count(y.readingDays, "day")}</span>
        </div>
      ))}
    </div>
  );
}
