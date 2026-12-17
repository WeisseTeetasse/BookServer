import { useState } from "react";
import { Link } from "react-router";
import { useRediscover } from "../../api/home";
import { Icon } from "../../components/Icon";
import { defineWidget, type WidgetProps } from "../types";
import { BookCover, bookHref, WidgetEmpty, WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";
import { daysAgo } from "../shared-time";
import "./rediscover.css";

// Unread books from the library, a new pick every day (the server shuffles
// once a day, so every screen shows the same). "Another" steps further along
// today's order without changing tomorrow's.

type Opts = { count: string };

function Rediscover({ opts, arranging }: WidgetProps<Opts>) {
  const count = Math.max(1, Number(opts.count) || 1);
  const [offset, setOffset] = useState(0);
  const q = useRediscover(count, offset);
  const { data, isPending, isPlaceholderData } = q;
  const books = data?.items ?? [];
  const one = count === 1;
  return (
    <>
      <WidgetHeader icon="shuffle" title="Rediscover">
        {data && data.total > count && (
          <button
            type="button"
            className="rd-next"
            tabIndex={arranging ? -1 : 0}
            onClick={() => setOffset((o) => (o + count) % data.total)}
            title="Show other picks from today's shuffle"
          >
            <Icon name="shuffle" size={14} stroke={2.2} /> Another
          </button>
        )}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : books.length === 0 ? (
        <WidgetEmpty icon="books" title="Nothing waiting">
          Every book in your library has been started. Time for new ones.
        </WidgetEmpty>
      ) : (
        <div className={`rd ${one ? "rd-one" : ""} ${isPlaceholderData ? "stale" : ""}`}>
          {books.map((b) => (
            <Link key={b.id} to={bookHref(b.id)} className="rd-book" tabIndex={arranging ? -1 : 0}>
              <BookCover book={b} size={one ? "full" : "thumb"} />
              <span className="rd-t">
                <b>{b.title}</b>
                <small>{b.authors.map((a) => a.name).join(", ")}</small>
                {one && b.series && (
                  <small className="rd-series">
                    {b.series.name}
                    {b.series.index != null && ` #${b.series.index}`}
                  </small>
                )}
                {one && <small className="rd-since">On your shelf since {daysAgo(b.addedAt)}</small>}
              </span>
            </Link>
          ))}
        </div>
      )}
    </>
  );
}

export default defineWidget<Opts>({
  type: "rediscover",
  name: "Rediscover",
  desc: "An unread book from your library, a new pick every day",
  icon: "shuffle",
  size: { w: 4, h: 4 },
  multi: true,
  defaults: { count: "1" },
  choices: [
    {
      key: "count",
      label: "Show",
      choices: [
        { value: "1", label: "One book" },
        { value: "3", label: "Three books" },
        { value: "5", label: "Five books" },
      ],
    },
  ],
  Component: Rediscover,
});
