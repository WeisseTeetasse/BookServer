// A read or given-up book that was open on the Kobo for longer: is it being
// read again, or was something looked up in it? Until this is answered the
// book keeps its status, dates and rating.
import { Link } from "react-router";
import type { ReviewItem } from "../api/review";
import { useBook } from "../api/library";
import { fmtDay, fmtMinutes } from "../api/bookpage";
import { Icon } from "../library/icons";
import { Cover, authorsText, statusLabel } from "../library/parts";
import { localDay } from "./RateReview";
import { Choice, type Decide } from "./ReviewPage";

export function RereadReview({ item, decide, skip }: { item: ReviewItem; decide: Decide; skip?: () => void }) {
  const full = useBook(item.book.id).data;
  const b = full ?? item.book;
  const status = statusLabel(b.status);
  const since = item.look && fmtDay(item.look.day);
  const facts: [string, string][] = [["Status", status]];
  if (full?.finishedAt) facts.push(["Finished", fmtDay(localDay(full.finishedAt))]);
  if (b.rating) facts.push(["Your rating", `${b.rating} ★`]);
  return (
    <>
      <p className="rv-lead">
        <Icon name="book" size={18} />
        <span>
          <b>Are you rereading this?</b>
          {item.look && ` You had it open on the Kobo for ${fmtMinutes(item.look.minutes)} since ${since}.`}
        </span>
      </p>
      <div className="rv-spread rv-one">
        <section className="rv-page" style={{ ["--cc" as string]: b.coverColor ?? "#8c7f6a" }}>
          <Link to={`/books/${b.id}`} className="rv-cover" title="Open the book">
            <Cover url={b.coverUrl} color={b.coverColor} title={b.title} full />
          </Link>
          <h2>{b.title}</h2>
          <p className="by">{authorsText(b) || "Unknown author"}</p>
          <dl className="rv-facts">
            {facts.map(([k, v]) => (
              <div key={k}>
                <dt>{k}</dt>
                <dd>{v}</dd>
              </div>
            ))}
          </dl>
        </section>
      </div>
      <div className="rv-choices">
        <Choice icon="book" title="Yes, reading it again" primary onClick={() => decide("reread")}>
          {since ? `A new reading, started ${since}. Its time and pages count.` : "A new reading starts."}
        </Choice>
        <Choice icon="search" title="No, just looking" onClick={() => decide("justLooking")}>
          It stays {status}, and nothing is counted.
        </Choice>
        {skip && (
          <button type="button" className="rv-skip" onClick={skip}>
            Decide later
          </button>
        )}
      </div>
    </>
  );
}
