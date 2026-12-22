import { Link } from "react-router";
import { useCurrentReads, type CurrentRead } from "../../api/home";
import { defineWidget, type WidgetProps } from "../types";
import { BookCover, bookHref, MoreLink, WidgetEmpty, WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";
import { daysAgo, duration } from "../shared-time";
import "./nowreading.css";

// Every book being read, most recently read first: cover, progress, what is
// left and when it was last opened. A card per book; the cards wrap to fill
// the widget and the rest are counted in the header.

function Card({ r, arranging }: { r: CurrentRead; arranging: boolean }) {
  const pct = Math.round((r.book.progress ?? 0) * 100);
  const left = [
    r.pagesLeft != null && `${r.pagesLeft} pages left`,
    r.minutesLeft != null && `about ${duration(r.minutesLeft)}`,
  ].filter(Boolean);
  return (
    <Link to={bookHref(r.book.id)} className="nr-card" tabIndex={arranging ? -1 : 0}>
      <BookCover book={r.book} />
      <span className="nr-t">
        <b>{r.book.title}</b>
        <small>{r.book.authors.map((a) => a.name).join(", ")}</small>
        <span className="nr-bar" aria-label={`${pct} percent read`}>
          <i style={{ width: `${pct}%` }} />
        </span>
        <span className="nr-meta">
          <b>{pct}%</b>
          {left.length > 0 && <span>{left.join(" · ")}</span>}
        </span>
        {r.lastReadAt && <small className="nr-when">Last read {daysAgo(r.lastReadAt)}</small>}
      </span>
    </Link>
  );
}

function NowReading({ size, arranging }: WidgetProps) {
  const q = useCurrentReads();
  const { data, isPending } = q;
  const reads = data ?? [];
  // Cards that fit: about 300 px wide and 2 rows (170 px) tall each.
  // Small, medium, large on the full board: 1, 2, 3 across; tablets: 1 or 2; phones: 1.
  const across = size.cols >= 12 ? Math.max(1, Math.floor(size.w / 4)) : size.cols >= 6 && size.w >= 6 ? 2 : 1;
  const down = Math.max(1, Math.floor((size.h + 0.4) / 2.2));
  const room = across * down;
  const shown = reads.slice(0, room);
  return (
    <>
      <WidgetHeader icon="open" title="Now reading">
        {reads.length > room && <MoreLink to="/library?status=reading">{reads.length - room} more</MoreLink>}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : shown.length === 0 ? (
        <WidgetEmpty icon="open" title="Nothing on the go">
          Start a book on your Kobo or mark one as reading and it shows up here.
        </WidgetEmpty>
      ) : (
        <div className={`nr ${shown.length > across ? "stacked" : ""}`} style={{ ["--across" as string]: Math.min(across, shown.length) }}>
          {shown.map((r) => (
            <Card key={r.book.id} r={r} arranging={arranging} />
          ))}
        </div>
      )}
    </>
  );
}

export default defineWidget({
  type: "nowreading",
  name: "Now reading",
  desc: "Books you are reading, with progress and what is left",
  icon: "open",
  size: { w: 8, h: 4 },
  Component: NowReading,
});
