// A book finished on the Kobo, in the review queue: stars (half steps) and,
// if you like, a review. OK sends both to Hardcover; Later leaves the book
// waiting; Skip drops the question. What was typed is kept in this browser
// until it is saved, so leaving the page loses nothing. A kept draft
// remembers the Hardcover review it was written against: if that changed
// meanwhile, the form shows the one there now before yours replaces it.
import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { useOwnReview, useSaveOwnReview, type OwnReview, type ReviewItem } from "../api/review";
import { useBook } from "../api/library";
import { fmtDay } from "../api/bookpage";
import { RatingStars } from "../library/RatingStars";
import { Icon } from "../library/icons";
import { Cover, Empty, authorsText, fmtIndex } from "../library/parts";
import { Choice, type Decide } from "./ReviewPage";

type Form = { rating: number; text: string; spoilers: boolean };
/** What was typed, and the Hardcover review the form showed when it was typed. */
type Draft = Form & { hardcoverText: string; hardcoverSpoilers: boolean };

const draftKey = (bookId: number) => `bookserver.review-draft.${bookId}`;

function readDraft(bookId: number): Draft | undefined {
  try {
    const d = JSON.parse(localStorage.getItem(draftKey(bookId)) ?? "null");
    if (d && typeof d.rating === "number" && typeof d.text === "string")
      return {
        rating: d.rating,
        text: d.text,
        spoilers: !!d.spoilers,
        // Drafts kept before this was stored: as if written against no review,
        // so any review on Hardcover now is shown.
        hardcoverText: typeof d.hardcoverText === "string" ? d.hardcoverText : "",
        hardcoverSpoilers: !!d.hardcoverSpoilers,
      };
  } catch {
    // unreadable or storage is off: start from the server's values
  }
}

function writeDraft(bookId: number, d: Draft | undefined) {
  try {
    if (d) localStorage.setItem(draftKey(bookId), JSON.stringify(d));
    else localStorage.removeItem(draftKey(bookId));
  } catch {
    // storage is full or off: the form still works
  }
}

type Props = { item: ReviewItem; decide: Decide; skip?: () => void };

export function RateReview(props: Props) {
  const { data, isError } = useOwnReview(props.item.book.id);
  if (isError && !data)
    return (
      <Empty icon="alert" title="This book could not be loaded">
        It will load again when the server answers.
      </Empty>
    );
  if (!data) return <div className="rv-loading" />;
  return <RateForm {...props} start={data} />;
}

function RateForm({ item, decide, skip, start: latest }: Props & { start: OwnReview }) {
  const b = item.book;
  const navigate = useNavigate();
  const save = useSaveOwnReview(b.id);
  const finishedAt = useBook(b.id).data?.finishedAt;
  // What the form was opened with; later refetches do not change it under
  // the person's hands. The server compares hardcoverText when saving.
  const [start] = useState(latest);
  const current = { hardcoverText: start.hardcoverText, hardcoverSpoilers: start.hardcoverSpoilers };
  const [form, setForm] = useState<Draft>(
    () => readDraft(b.id) ?? { rating: start.rating ?? 0, text: start.text, spoilers: start.spoilers, ...current },
  );
  // Nothing changes while saving: what is on screen is what was sent, and
  // nothing typed meanwhile is dropped with the saved draft (BS-45).
  const saving = save.isPending;
  const change = (p: Partial<Draft>) => {
    if (saving) return;
    const next = { ...form, ...p };
    setForm(next);
    writeDraft(b.id, next);
  };
  const changed = item.reason === "hardcoverChanged" && start.state === "conflict";
  // The review on Hardcover is no longer the one the draft was written against.
  const moved = !changed && (form.hardcoverText !== current.hardcoverText || form.hardcoverSpoilers !== current.hardcoverSpoilers);
  const showTheirs = changed || moved;

  // hardcoverText is the review the form shows: the one there now, shown
  // beside the draft when it changed since (the server refuses to replace
  // any other).
  const ok = () =>
    save.mutate(
      { rating: form.rating, text: form.text, spoilers: form.spoilers, hardcoverText: start.hardcoverText },
      { onSuccess: () => writeDraft(b.id, undefined) },
    );

  return (
    <>
      <p className="rv-lead">
        <Icon name="star" size={18} />
        <span>
          {changed ? (
            <>
              <b>Which review should stay?</b> Yours was not sent: the one on Hardcover changed in the meantime.
            </>
          ) : moved ? (
            <>
              <b>Hardcover's review changed</b> since you started writing yours. Both are shown below.
            </>
          ) : (
            <>
              <b>How was it?</b> You finished this book{finishedAt ? ` on ${fmtDay(localDay(finishedAt))}` : ""}.
            </>
          )}
        </span>
      </p>
      <div className="rv-spread rv-match rv-rate">
        <section className="rv-page rv-mine" style={{ ["--cc" as string]: b.coverColor ?? "#8c7f6a" }}>
          <span className="kick">Finished</span>
          <Link to={`/books/${b.id}`} className="rv-cover" title="Open the book">
            <Cover url={b.coverUrl} color={b.coverColor} title={b.title} full />
          </Link>
          <h2>{b.title}</h2>
          <p className="by">{authorsText(b) || "Unknown author"}</p>
          {b.series && (
            <p className="rv-none">
              {b.series.name}
              {b.series.index != null && ` · ${fmtIndex(b.series.index)}`}
            </p>
          )}
        </section>
        <section className="rv-page rv-hc rv-form">
          <span className="kick">Your rating</span>
          <div className="rv-stars">
            <RatingStars value={form.rating} onRate={(rating) => change({ rating })} />
            <span>{form.rating > 0 ? `${form.rating} of 5` : "Pick your stars"}</span>
          </div>
          <label className="kick" htmlFor={`rv-text-${item.id}`}>
            Your review <i>optional</i>
          </label>
          <textarea
            id={`rv-text-${item.id}`}
            value={form.text}
            onChange={(e) => change({ text: e.target.value })}
            readOnly={saving}
            placeholder="What stayed with you?"
            rows={10}
          />
          <label className="rv-spoil">
            <input type="checkbox" checked={form.spoilers} disabled={saving} onChange={(e) => change({ spoilers: e.target.checked })} />
            Contains spoilers
          </label>
          {showTheirs && (
            <div className="rv-theirs">
              <span className="kick">On Hardcover now</span>
              <blockquote>{start.hardcoverText || "No review."}</blockquote>
              {start.hardcoverText && start.hardcoverSpoilers && <p className="rv-none">Marked as containing spoilers.</p>}
              {moved && (
                <button
                  type="button"
                  className="rv-skip"
                  disabled={saving}
                  onClick={() => change({ text: start.hardcoverText, spoilers: start.hardcoverSpoilers, ...current })}
                >
                  Use this one
                </button>
              )}
            </div>
          )}
          {!start.linked && <p className="rv-none">This book has no match on Hardcover yet. Your review is kept here and sent once it has one.</p>}
        </section>
      </div>
      <div className="rv-choices">
        <Choice icon="check" title={save.isPending ? "Saving…" : "OK"} primary onClick={ok} disabled={form.rating <= 0 || save.isPending}>
          {form.rating <= 0
            ? "Pick your stars first."
            : showTheirs
              ? "Yours replaces the one on Hardcover."
              : form.text.trim()
                ? "Stars and review go to Hardcover."
                : "Your stars go to Hardcover."}
        </Choice>
        <Choice
          icon="x"
          title={changed ? "Keep Hardcover's" : "Skip"}
          disabled={saving}
          // The draft goes only once the server took the skip; if it fails,
          // the book comes back with what was typed (BS-44).
          onClick={() => decide("skip", undefined, undefined, () => writeDraft(b.id, undefined))}
        >
          {changed ? "The review written here is dropped." : "No rating; you are not asked again."}
        </Choice>
        <button type="button" className="rv-skip" onClick={() => (skip ? skip() : navigate("/"))}>
          Later
        </button>
        {save.isError && (
          <p className="rv-err" role="alert">
            Not saved: {save.error.message}
          </p>
        )}
      </div>
    </>
  );
}

/** The local day of a time, as YYYY-MM-DD. */
function localDay(at: string) {
  const d = new Date(at);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}
