// One highlight as a quote card: the words, your note, where it is from and where it was made.
import { memo, useState } from "react";
import { Link } from "react-router";
import { Icon } from "../library/icons";
import { Cover } from "../library/parts";
import {
  coverUrl,
  placeLabel,
  useDeleteHighlight,
  useHighlightOnHardcover,
  useRestoreHighlight,
  useStarHighlight,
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
  const hc = useHighlightOnHardcover();
  const [unlinkedHint, setUnlinkedHint] = useState(false);
  const where = placeLabel(h);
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
      {h.chapterTitle && <p className="hl-chapter">{h.chapterTitle}</p>}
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
          <small>
            {inTrash
              ? `deleted ${h.deletedBy === "kobo" ? "on the Kobo" : "here"}, ${day(h.deletedAt!)}`
              : `${day(h.createdAt)} · ${h.source === "web" ? "Web reader" : "Kobo"}`}
          </small>
        </span>
        <span className="hl-actions">
          {inTrash ? (
            <button type="button" className="hl-btn" title="Restore" aria-label="Restore" onClick={() => restore.mutate(h.id)}>
              <Icon name="restore" size={16} stroke={2} />
            </button>
          ) : (
            <>
              <HardcoverButton
                h={h}
                pending={hc.isPending ? (hc.variables.send ? "sending" : "removing") : null}
                onClick={() => {
                  if (!h.hardcoverLinked && !h.onHardcover) setUnlinkedHint((v) => !v);
                  else hc.mutate({ id: h.id, send: !h.onHardcover });
                }}
              />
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
                title={h.source === "web" ? "Delete" : "Delete here (stays on the Kobo)"}
                aria-label="Delete"
                onClick={() => del.mutate(h.id)}
              >
                <Icon name="trash" size={16} stroke={2} />
              </button>
            </>
          )}
        </span>
      </figcaption>
      {hc.isError && !inTrash && (
        <p className="hl-hc-msg error" role="alert">
          <span>
            {hc.variables.send ? "Not sent to Hardcover" : "Still on Hardcover"}: {hc.error.message}.
          </span>
          <button type="button" onClick={() => hc.mutate(hc.variables)}>
            Try again
          </button>
        </p>
      )}
      {unlinkedHint && !h.hardcoverLinked && !inTrash && (
        <p className="hl-hc-msg" role="status">
          <span>
            This book is not linked to Hardcover yet. <Link to={`/books/${h.bookId}`}>Open the book</Link>
          </span>
        </p>
      )}
    </figure>
  );
});

/** Sends this highlight to Hardcover; once there, takes it off again. Not `disabled` when it cannot:
    then it would not be reachable by keyboard or touch to say why. */
function HardcoverButton({ h, pending, onClick }: { h: Highlight; pending: "sending" | "removing" | null; onClick: () => void }) {
  const off = !h.hardcoverLinked && !h.onHardcover;
  const label =
    pending === "sending" ? "Sending to Hardcover" : pending ? "Removing from Hardcover" : h.onHardcover ? "Remove from Hardcover" : "Send to Hardcover";
  const title = pending
    ? `${label}…`
    : h.onHardcover
      ? `Sent to Hardcover${h.hardcoverSentAt ? ` on ${day(h.hardcoverSentAt)}` : ""}. Click to remove it there`
      : off
        ? "Not linked to Hardcover"
        : "Send to Hardcover";
  return (
    <button
      type="button"
      className={`hl-btn hl-send ${h.onHardcover ? "on" : ""} ${pending ? "busy" : ""}`}
      title={title}
      aria-label={label}
      aria-disabled={off || pending !== null}
      aria-busy={pending !== null}
      onClick={() => pending === null && onClick()}
    >
      {pending ? <i className="hl-spin" /> : <Icon name="send" size={16} stroke={2} />}
      {h.onHardcover && !pending && (
        <span className="hl-sent">
          <Icon name="check" size={9} stroke={4} />
        </span>
      )}
    </button>
  );
}
