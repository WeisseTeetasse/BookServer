import { Link } from "react-router";
import { KIND_DUPLICATE, KIND_GONE, KIND_MATCH, KIND_RATE, KIND_REREAD, useReviewQueue } from "../../api/review";
import { defineWidget, type WidgetProps } from "../types";
import { BookCover, WidgetEmpty, WidgetHeader, WidgetLoading, MoreLink, failed, WidgetError } from "../shared";

const WIDGET_KINDS = [KIND_RATE, KIND_REREAD, KIND_DUPLICATE, KIND_MATCH, KIND_GONE].join(",");

// How many decisions wait, what kind, and the covers of the next few books.
function ReviewQueue({ arranging }: WidgetProps) {
  // Only the next few covers of the kinds shown here; the counts are the whole queue's.
  const q = useReviewQueue(WIDGET_KINDS, 8);
  const { data, isPending } = q;
  if (isPending) return <WidgetLoading />;
  const dup = data?.byKind[KIND_DUPLICATE] ?? 0;
  const hc = (data?.byKind[KIND_MATCH] ?? 0) + (data?.byKind[KIND_GONE] ?? 0);
  const rate = data?.byKind[KIND_RATE] ?? 0;
  const again = data?.byKind[KIND_REREAD] ?? 0;
  const total = rate + again + dup + hc;
  const next = data?.items ?? [];
  return (
    <>
      <WidgetHeader icon="check" title="Review">
        {total > 0 && <MoreLink to="/review">Start</MoreLink>}
      </WidgetHeader>
      {failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : total === 0 ? (
        <WidgetEmpty icon="check" title="All caught up">
          Finished books to rate, rereads, duplicates and books Hardcover could not place wait here.
        </WidgetEmpty>
      ) : (
        <Link to="/review" className="rq" tabIndex={arranging ? -1 : 0}>
          <span className="rq-n">
            <b>{total}</b>
            <small>
              {[rate && `${rate} to rate`, again && `${again} reread${again === 1 ? "" : "s"}?`, dup && `${dup} possible duplicate${dup === 1 ? "" : "s"}`, hc && `${hc} to match on Hardcover`]
                .filter(Boolean)
                .join(" · ")}
            </small>
          </span>
          <span className="rq-covers">
            {next.map((i, k) => (
              <span key={i.id} style={{ ["--k" as string]: k }}>
                <BookCover book={i.book} />
              </span>
            ))}
          </span>
        </Link>
      )}
    </>
  );
}

export default defineWidget({
  type: "review",
  name: "Review queue",
  desc: "Books to rate, rereads, duplicates and Hardcover matches waiting for you",
  icon: "check",
  size: { w: 4, h: 4 },
  Component: ReviewQueue,
});
