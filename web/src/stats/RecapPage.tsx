// The month told in one look: its best book, the figures and the days.
import { Link } from "react-router";
import { useStatsMonth, type StatsMonth } from "../api/stats";
import { authorNames, addMonths, count, dayOf, dayText, hours, monthName, num, title, WEEKDAYS, weekday, word, yearOf } from "./format";
import { monthArrows, useMonthParam } from "./MonthPage";
import { Bk, byKey, DayBars, Figure, Head, Loaded, Nothing, pagesText, Stars } from "./parts";

export function RecapPage() {
  const q = useStatsMonth(useMonthParam());
  return <Loaded q={q} name="Recap">{(m) => <Recap m={m} />}</Loaded>;
}

/** The month in two or three sentences. */
export function tell(m: StatsMonth): string {
  const books = byKey(m.books);
  const out: string[] = [];
  const running = m.today.startsWith(m.month);
  if (m.before && m.sum.pages > 0 && m.before.pages > 0) {
    const d = m.sum.pages - m.before.pages;
    const name = monthName(`${addMonths(m.month, -1)}-01`);
    const n = m.sum.books;
    const more = n - m.before.books;
    const pages = d === 0 ? `That is as many as in ${name}` : `That is ${num(Math.abs(d))} ${d < 0 ? "fewer" : "more"} than in ${name}`;
    const than = more === 0 ? `as many as in ${name}` : `${word(Math.abs(more)).toLowerCase()} ${more > 0 ? "more" : "fewer"} than in ${name}`;
    out.push(`${pages}${running ? " so far" : ""}, and you finished ${count(n, "book")}, ${than}.`);
  } else if (m.sum.books > 0) {
    out.push(`You finished ${count(m.sum.books, "book")}.`);
  }
  if (m.sum.listened > 0) out.push(m.sum.listened === m.sum.books ? "You listened to all of them." : `${word(m.sum.listened)} of them you listened to.`);
  if (m.bestDay) {
    const day = m.days.find((d) => d.day === m.bestDay!.day);
    const names = (when: "finished" | "started") => day?.books.filter((b) => b[when]).map((b) => title(books[b.key].title)).join(" and ");
    const [done, begun] = [names("finished"), names("started")];
    const what = [done && `finished ${done}`, begun && `started ${begun}`].filter(Boolean).join(" and ");
    out.push(`Your biggest day was ${WEEKDAYS[weekday(m.bestDay.day)]} the ${ordinal(dayOf(m.bestDay.day))} with ${count(m.bestDay.pages, "page")}${what ? `, when you ${what}` : ""}.`);
  }
  return out.join(" ");
}

const ordinal = (n: number) => `${n}${n % 10 === 1 && n !== 11 ? "st" : n % 10 === 2 && n !== 12 ? "nd" : n % 10 === 3 && n !== 13 ? "rd" : "th"}`;

function Recap({ m }: { m: StatsMonth }) {
  const books = byKey(m.books);
  const start = `${m.month}-01`;
  const name = monthName(start);
  const top = m.bookOfMonth ? books[m.bookOfMonth] : undefined;
  const rest = m.finished.map((k) => books[k]).filter((b) => b !== top).sort((a, b) => (b.pages ?? 0) - (a.pages ?? 0));
  const most = Math.max(1, ...rest.map((b) => b.pages ?? 0));
  const read = m.sum.pages > 0 || m.sum.books > 0;
  return (
    <>
      <Head small={yearOf(start)} {...monthArrows(m)}>
        Your {name}
      </Head>
      {!read ? (
        <section className="sx-card">
          <h2>Nothing to tell about {name} {m.today.startsWith(m.month) && "yet"}</h2>
          <Nothing>No reading was logged and no book was finished.</Nothing>
        </section>
      ) : (
        <div className={`sx-recap ${top ? "" : "alone"}`}>
          {top && (
            <section className="sx-panel sx-bom">
              <span className="sx-cap">Book of the month</span>
              <Bk b={top} w={330} full />
              <h2>{top.bookId ? <Link to={`/books/${top.bookId}`}>{title(top.title)}</Link> : title(top.title)}</h2>
              <p>{authorNames(top.authors)}</p>
              <Stars value={top.rating} />
              <span className="sx-k">
                {pagesText(top)}
                {top.finishedAt?.startsWith(m.month) && top.days ? ` in ${count(top.days, "day")}` : ""}
              </span>
            </section>
          )}
          <div className="sx-tell">
            <section className="sx-panel sx-say">
              <h2>
                {m.sum.pages > 0 ? (
                  <>
                    You read <em>{num(m.sum.pages)}</em> pages in {name}.
                  </>
                ) : (
                  <>
                    You finished <em>{num(m.sum.books)}</em> {m.sum.books === 1 ? "book" : "books"} in {name}.
                  </>
                )}
              </h2>
              <p>{tell(m)}</p>
              <div className="sx-f5">
                <Figure v={m.sum.books}>books finished</Figure>
                {m.sum.readingDays > 0 && <Figure v={m.sum.readingDays}>days with reading</Figure>}
                {m.sum.minutes > 0 && <Figure v={hours(m.sum.minutes)}>on the Kobo</Figure>}
                {m.ratingAverage !== undefined && <Figure v={m.ratingAverage.toFixed(1)}>average rating</Figure>}
                {m.goal && (
                  <Figure v={`${m.goal.books} of ${m.goal.goal}`}>year goal by then</Figure>
                )}
              </div>
            </section>
            {rest.length > 0 && (
              <section className="sx-panel sx-also">
                <span className="sx-cap">Also finished, sized by page count</span>
                <div>
                  {rest.map((b) => (
                    <div key={b.key}>
                      <Bk b={b} w={Math.round(56 + ((b.pages ?? 0) / most) * 90)} note={b.finishedAt && dayText(b.finishedAt)} />
                      <span className="sx-k">{pagesText(b)}</span>
                    </div>
                  ))}
                </div>
              </section>
            )}
            {m.sum.pages > 0 && (
              <section className="sx-panel sx-also">
                <span className="sx-cap">Pages, day by day</span>
                <DayBars days={m.days} />
              </section>
            )}
          </div>
        </div>
      )}
    </>
  );
}
