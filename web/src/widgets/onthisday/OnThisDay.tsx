import { Link } from "react-router";
import type { BookSummary } from "../../api/client";
import { useOnThisDay } from "../../api/home";
import { defineWidget, type WidgetProps } from "../types";
import { BookCover, bookHref, WidgetEmpty, WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";
import { shortDay } from "../shared-time";
import "./onthisday.css";

// What you were reading in the week around today's date, one or more years
// back: books finished or started that week and books open on the day.

type Opts = { yearsAgo: string };

const LABEL: Record<"finished" | "started" | "reading", string> = {
  finished: "Finished",
  started: "Started",
  reading: "Reading",
};

function OnThisDay({ opts, arranging }: WidgetProps<Opts>) {
  const years = Math.max(1, Number(opts.yearsAgo) || 1);
  const q = useOnThisDay(years);
  const { data, isPending } = q;
  const title = years === 1 ? "A year ago" : `${years} years ago`;
  const groups = data
    ? (["finished", "started", "reading"] as const).flatMap((k) => data[k].map((b): [typeof k, BookSummary] => [k, b]))
    : [];
  return (
    <>
      <WidgetHeader icon="calendar" title={title}>
        {data && <span className="otd-when">{shortDay(data.from)} – {shortDay(data.to, true)}</span>}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : groups.length === 0 ? (
        <WidgetEmpty icon="calendar" title="A quiet week">
          Nothing was started or finished around this day {years === 1 ? "last year" : `${years} years ago`}.
        </WidgetEmpty>
      ) : (
        <div className="strip otd">
          {groups.map(([k, b]) => (
            <Link key={`${k}${b.id}`} to={bookHref(b.id)} className="strip-item" tabIndex={arranging ? -1 : 0} title={b.title}>
              <span className="otd-c">
                <BookCover book={b} />
                <span className={`otd-tag otd-${k}`}>{LABEL[k]}</span>
              </span>
              <span className="strip-cap">
                <b>{b.title}</b>
                <small>{b.authors.map((a) => a.name).join(", ")}</small>
              </span>
            </Link>
          ))}
        </div>
      )}
    </>
  );
}

export default defineWidget<Opts>({
  type: "onthisday",
  name: "This day last year",
  desc: "What you were reading around this day a year ago",
  icon: "calendar",
  size: { w: 8, h: 4 },
  multi: true,
  defaults: { yearsAgo: "1" },
  choices: [
    {
      key: "yearsAgo",
      label: "Look back",
      choices: [1, 2, 3, 5, 10].map((n) => ({ value: String(n), label: n === 1 ? "One year" : `${n} years` })),
    },
  ],
  title: (o) => (Number(o.yearsAgo) > 1 ? `${o.yearsAgo} years ago` : "This day last year"),
  Component: OnThisDay,
});
