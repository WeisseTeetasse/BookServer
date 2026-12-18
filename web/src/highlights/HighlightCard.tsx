// One highlight as a quote card: the words, your note, and where it is from.
import { memo } from "react";
import { Link } from "react-router";
import { Icon } from "../library/icons";
import { Cover } from "../library/parts";
import {
  coverUrl,
  useDeleteHighlight,
  useRestoreHighlight,
  useStarHighlight,
  whereLabel,
  type Highlight,
} from "../api/highlights";

/** Text that already starts with a quotation mark gets no extra ones. */
const QUOTED = /^["“‘'«„]/;
const CLOSED = /["”’'»]$/;

const day = (s: string) => new Date(s).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });

export const HighlightCard = memo(function HighlightCard({ h, showBook = true }: { h: Highlight; showBook?: boolean }) {
  const star = useStarHighlight();
  const del = useDeleteHighlight();
  const restore = useRestoreHighlight();
  const where = whereLabel(h);
  const inTrash = h.deletedAt != null;
  return (
    <figure className={`hl-card ${h.starred ? "starred" : ""}`} style={{ ["--cc" as string]: h.coverColor ?? "#8c7f6a" }}>
      <blockquote className={`hl-quote ${QUOTED.test(h.text) ? "own" : ""} ${CLOSED.test(h.text) ? "own-end" : ""}`}>{h.text}</blockquote>
      {h.note && (
        <p className="hl-note">
          <Icon name="highlighter" size={13} stroke={2} />
          {h.note}
        </p>
      )}
      <figcaption className="hl-foot">
        {showBook && (
          <Link to={`/books/${h.bookId}`} className="hl-book">
            <Cover url={coverUrl(h)} color={h.coverColor} className="hl-cv" />
            <span>
              <b>{h.bookTitle}</b>
              <small>{h.authors.join(", ")}</small>
            </span>
          </Link>
        )}
        <span className="hl-where">
          {where && <span title={h.pageSource === "estimate" ? "Estimated from the page count" : undefined}>{where}</span>}
          <small>{inTrash ? `deleted ${h.deletedBy === "kobo" ? "on the Kobo" : "here"}, ${day(h.deletedAt!)}` : day(h.createdAt)}</small>
        </span>
        <span className="hl-actions">
          {inTrash ? (
            <button type="button" className="hl-btn" title="Restore" aria-label="Restore" onClick={() => restore.mutate(h.id)}>
              <Icon name="restore" size={16} stroke={2} />
            </button>
          ) : (
            <>
              <button
                type="button"
                className={`hl-btn hl-star ${h.starred ? "on" : ""}`}
                title={h.starred ? "Unstar" : "Star"}
                aria-label={h.starred ? "Unstar" : "Star"}
                aria-pressed={h.starred}
                onClick={() => star.mutate({ id: h.id, starred: !h.starred })}
              >
                <Icon name="star" size={16} stroke={2} />
              </button>
              <button
                type="button"
                className="hl-btn"
                title="Delete here (stays on the Kobo)"
                aria-label="Delete"
                onClick={() => del.mutate(h.id)}
              >
                <Icon name="trash" size={16} stroke={2} />
              </button>
            </>
          )}
        </span>
      </figcaption>
    </figure>
  );
});
