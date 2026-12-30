// The year's goal: every finished book is a step up.
import { useStatsGoal, type StatsBook, type StatsGoal } from "../api/stats";
import { count, daysBetween, dayText, minutes, MONTHS, num, short, title, word } from "./format";
import { byKey, Bk, Card, Head, Loaded, useWidth, useYear, Years } from "./parts";

export function GoalPage() {
  const year = useYear();
  const q = useStatsGoal(year === 0 ? undefined : year);
  return <Loaded q={q} name="Goal">{(g) => <Goal g={g} />}</Loaded>;
}

/** What is still missing, or by how much it was passed. */
export function headline(g: StatsGoal): string {
  const n = g.finished.length;
  if (!g.goal) return `${word(n)} ${n === 1 ? "book" : "books"} finished`;
  const left = g.goal - n;
  const over = `${g.year}-12-31` < g.today;
  if (left === 0) return "Goal reached";
  if (left < 0) return `Goal passed by ${word(-left).toLowerCase()}`;
  return `${word(left)} ${left === 1 ? "book" : "books"} ${over ? "short" : "to go"}`;
}

function pace(g: StatsGoal): string {
  const by = Math.abs(g.ahead);
  const how = by < 0.5 ? "you are right on it" : by < 1 ? `you are less than one book ${g.ahead < 0 ? "behind" : "ahead"}` : `you are ${count(Math.round(by), "book")} ${g.ahead < 0 ? "behind" : "ahead"}`;
  return `An even pace would be ${g.expected} today, so ${how} with ${g.daysLeft === 0 ? "no day" : count(g.daysLeft, "day")} left.`;
}

function Goal({ g }: { g: StatsGoal }) {
  const books = byKey(g.books);
  const n = g.finished.length;
  const over = `${g.year}-12-31` < g.today;
  const next = g.next && books[g.next.key];
  const most = Math.max(1, ...g.goals.map((y) => Math.max(y.goal, y.books)));
  const years = [...new Set([Number(g.today.slice(0, 4)), g.year, ...g.goals.map((y) => y.year)])].sort((a, b) => b - a);
  const reach = g.next && next && n + 1 >= (g.goal ?? Infinity) && n < (g.goal ?? 0);
  return (
    <>
      <Head scope={<Years years={years} at={g.year} />}>Goal</Head>
      <div className="sx-goal">
        <Card title={headline(g)} sub={`Every finished book moves you up.${g.goal ? ` The line is an even pace to ${g.goal}.` : " There is no goal for a number of books this year; set one on Hardcover."}`}>
          <Steps g={g} done={g.finished.map((k) => books[k])} />
        </Card>
        <div className="sx-goalside">
          {g.goal ? (
            <Card title={over ? "How it ended" : g.ahead <= -1 ? "Behind the pace" : g.ahead >= 1 ? "Ahead of the pace" : "On pace"}>
              <div className="sx-huge">
                {n}
                <small> of {count(g.goal, "book")}</small>
              </div>
              {!over && <p className="sx-say2">{pace(g)}</p>}
            </Card>
          ) : null}
          {!over && (
            <Card title="Where the year ends up">
              <div className="sx-next">
                {next && <Bk b={next} w={92} />}
                <div>
                  <b>{reach ? `Finish ${title(next.title)} and you reach ${g.goal}` : `About ${count(g.forecast, "book")} at this rate`}</b>
                  {next && (
                    <span className="sx-k">
                      {!reach && `${title(next.title)} is next. `}
                      {[g.next!.minutesLeft && `About ${minutes(g.next!.minutesLeft)} left`, g.next!.pagesLeft && count(g.next!.pagesLeft, "page")].filter(Boolean).join(", ")}.{" "}
                      {g.minutesPerDay > 0 && `Your average over the last 30 days is ${g.minutesPerDay} minutes a day.`}
                    </span>
                  )}
                </div>
              </div>
            </Card>
          )}
          {g.goals.length > 0 && (
            <Card title="Your goals" sub="The mark is the goal of that year.">
              <div className="sx-genres sx-goals">
                {g.goals.map((y) => (
                  <div key={y.year} className={y.year === g.year ? "on" : ""}>
                    <span>{y.year}</span>
                    <div className="br">
                      <i style={{ width: `${(y.books / most) * 100}%` }} />
                      <u style={{ left: `${(y.goal / most) * 100}%` }} />
                    </div>
                    <span>
                      {y.books} of {y.goal}
                    </span>
                  </div>
                ))}
              </div>
            </Card>
          )}
        </div>
      </div>
    </>
  );
}

function Steps(props: { g: StatsGoal; done: StatsBook[] }) {
  const [ref, W] = useWidth<HTMLDivElement>(1000);
  return <div ref={ref}>{W > 0 && <Climb {...props} W={W} />}</div>;
}

function Climb({ g, done, W }: { g: StatsGoal; done: StatsBook[]; W: number }) {
  const H = Math.round(Math.min(690, Math.max(340, W * 0.68)));
  const w = Math.min(30, Math.max(14, Math.round(W / 30)));
  const start = `${g.year}-01-01`;
  const end = `${g.year}-12-31`;
  const top = Math.max(g.goal ?? 0, done.length, 5);
  const x = (day: string) => 30 + (daysBetween(start, day) / daysBetween(start, end)) * (W - 30 - w / 2 - 4);
  const y = (k: number) => H - 44 - (k / top) * (H - 44 - w * 0.9);
  const every = [1, 2, 5, 10, 20, 50, 100].find((s) => top / s <= 6) ?? 200;
  const grid = Array.from({ length: Math.floor(top / every) }, (_, i) => (i + 1) * every).filter((k) => !g.goal || Math.abs(k - g.goal) >= every / 2 || k === g.goal);
  const until = g.today < end ? g.today : end;
  return (
    <div className="sx-steps" style={{ height: H }}>
      <svg width={W} height={H} role="img" aria-label={`${done.length} books finished in ${g.year}${g.goal ? `, goal ${g.goal}` : ""}`}>
        {grid.map((k) => (
          <g key={k}>
            <path d={`M30 ${y(k)}H${W}`} stroke="#e6dfd0" />
            <text x={0} y={y(k) + 5}>
              {k}
            </text>
          </g>
        ))}
        {g.goal ? (
          <>
            <path d={`M30 ${y(g.goal)}H${W}`} stroke="#c2562b" strokeWidth={2} />
            <text x={0} y={y(g.goal) + 5}>
              {num(g.goal)}
            </text>
            <path d={`M${x(start)} ${y(0)}L${x(end)} ${y(g.goal)}`} stroke="#8c8679" strokeWidth={2} strokeDasharray="2 7" strokeLinecap="round" />
          </>
        ) : null}
        <path d={`M30 ${y(0)}H${W}`} stroke="#2b2a26" strokeWidth={2} />
        {MONTHS.map((m, i) => (
          <text key={m} x={x(`${g.year}-${String(i + 1).padStart(2, "0")}-15`)} y={H - 16} textAnchor="middle">
            {W < 620 ? m[0] : short(m)}
          </text>
        ))}
        <path d={`M30 ${y(0)}${done.map((b, i) => `H${x(b.finishedAt!).toFixed(1)}V${y(i + 1).toFixed(1)}`).join("")}H${x(until).toFixed(1)}`} fill="none" stroke="#2f4a3a" strokeWidth={3} strokeLinejoin="round" />
      </svg>
      {done.map((b, i) => (
        <Bk key={b.key} b={b} w={w} many style={{ left: x(b.finishedAt!) - w / 2, top: y(i + 1) - w * 0.75, zIndex: i + 1 }} note={`book ${i + 1}, ${dayText(b.finishedAt!)}`} />
      ))}
    </div>
  );
}
