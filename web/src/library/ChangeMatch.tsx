// Change match (owner, 2026-12-26): a book linked to the wrong Hardcover book
// is linked to another one from its book page, with the same candidates and
// search as the review screen. The server takes back what came from the old
// book and moves Up next; this only shows the choice and sends it.
import { useState } from "react";
import { ApiError, type Book } from "../api/client";
import { reason } from "../api/queryClient";
import { useChangeMatch, useHardcoverMatch, type HardcoverBook, type HardcoverLinkedShelf, type HardcoverMatch } from "../api/review";
import { HCRow, MatchPicker } from "../review/MatchPicker";
import { Icon } from "./icons";
import { Dialog } from "./overlay";
import "../review/review.css";
import "./changematch.css";

const SHELF: Record<string, string> = { want: "Want to read", reading: "Reading", paused: "Paused", read: "Read", dnf: "DNF" };
const FIELD: Record<string, string> = { status: "status", progress: "progress", rating: "rating", started: "start date", finished: "finish date" };

/** The link on the book page, and the dialog it opens. */
export function ChangeMatch({ b }: { b: Book }) {
  const [open, setOpen] = useState(false);
  const linked = b.hardcoverId != null;
  return (
    <>
      <button type="button" className="bp-lnk" onClick={() => setOpen(true)}>
        <Icon name="restore" size={13} /> {linked ? "Change match" : "Match on Hardcover"}
      </button>
      {open && <ChangeDialog b={b} onClose={() => setOpen(false)} />}
    </>
  );
}

function ChangeDialog({ b, onClose }: { b: Book; onClose: () => void }) {
  const { data: match, isPending, error } = useHardcoverMatch(b.id);
  const change = useChangeMatch(b.id);
  const [picked, setPicked] = useState<number | null>(null);
  const [found, setFound] = useState<HardcoverBook[]>([]);
  const [removeOld, setRemoveOld] = useState(false);
  const [done, setDone] = useState<{ to: HardcoverBook; m: HardcoverMatch; old?: HardcoverLinkedShelf }>();
  // A book never matched has no match yet (404): only the search then.
  const noMatch = error instanceof ApiError && error.status === 404;

  const old = b.hardcoverId != null ? match?.linked : undefined;
  const current = b.hardcoverId ?? undefined;
  const pickedBook = [...(match?.candidates ?? []).map((c) => c.book), ...found].find((h) => h.id === picked);
  const others = old ? old.book.libraryBookIds.filter((id) => id !== b.id) : [];
  const canRemove = !!old && others.length === 0 && (!!old.shelfStatus || old.upNext);

  const go = (id: number) => {
    const to = [...(match?.candidates ?? []).map((c) => c.book), ...found].find((h) => h.id === id);
    if (!to || id === current || change.isPending) return;
    change.mutate(
      { hardcoverBookId: id, removeOld: canRemove && removeOld },
      { onSuccess: (m) => setDone({ to, m, old }) },
    );
  };

  if (done) {
    const restored = done.m.restored ?? [];
    return (
      <Dialog title="Match changed" onClose={onClose}>
        <div className="cm cm-done">
          <p>
            <b>{b.title}</b> is now matched to <b>{done.to.title}</b>. Its details come from that book, apart from what you edited by hand.
          </p>
          {restored.length > 0 && (
            <p>The {list(restored.map((f) => FIELD[f] ?? f))} came from the old book and went back to what {restored.length > 1 ? "they were" : "it was"} before.</p>
          )}
          {done.m.removingOld && done.old && <p>“{done.old.book.title}” is being taken off your Hardcover shelf.</p>}
          {!done.m.removingOld && done.old?.shelfStatus && (
            <p>
              “{done.old.book.title}” stays on your Hardcover shelf as {SHELF[done.old.shelfStatus] ?? done.old.shelfStatus}.
            </p>
          )}
          <div className="dlg-actions">
            <button type="button" className="btn-dark" autoFocus onClick={onClose}>
              Done
            </button>
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog title={current ? "Change match" : "Match on Hardcover"} onClose={onClose} wide>
      <div className="cm">
        {old && (
          <section className="cm-now">
            <span className="kick">Matched now</span>
            <div className="rv-rows">
              <HCRow row={{ book: old.book }} self={b.id} on={false} pick={() => {}} link={() => {}} still />
            </div>
            <p className="cm-shelf">
              {old.shelfStatus ? `On your Hardcover shelf as ${SHELF[old.shelfStatus] ?? old.shelfStatus}` : "Not on your Hardcover shelf"}
              {old.upNext && " and on Up next"}.
            </p>
          </section>
        )}
        <section className="cm-pick">
          <span className="kick">{current ? "Match it to" : "Which book is this on Hardcover?"}</span>
          <MatchPicker
            self={b.id}
            candidates={match?.candidates}
            isPending={isPending && !noMatch}
            hide={current ? (h) => h.id === current : undefined}
            picked={picked}
            pick={setPicked}
            link={go}
            onFound={setFound}
            autoFocus
          />
        </section>

        {pickedBook && (
          <div className="cm-foot">
            {current && (
              <p className="cm-note">
                Reading status, rating and dates that came from the old book go back to what they were. Details and a cover you edited by hand stay.
                {old?.upNext && " The new book takes the old one’s place on Up next."}
              </p>
            )}
            {canRemove && old && (
              <label className="cm-check">
                <input type="checkbox" checked={removeOld} onChange={(e) => setRemoveOld(e.target.checked)} />
                <span>
                  Also take “{old.book.title}” off my Hardcover shelf{old.upNext ? " and Up next" : ""}
                  {old.shelfStatus && <small> It is there as {SHELF[old.shelfStatus] ?? old.shelfStatus}; its dates and rating there go too.</small>}
                </span>
              </label>
            )}
            {old && others.length > 0 && (
              <p className="cm-note">“{old.book.title}” stays on your Hardcover shelf: another book in your library is matched to it.</p>
            )}
            {change.isError && <p className="cm-err">The match was not changed: {reason(change.error)}.</p>}
          </div>
        )}
        <div className="dlg-actions">
          <button type="button" className="btn-ghost" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="btn-dark" disabled={!pickedBook || change.isPending} onClick={() => picked && go(picked)}>
            {pickedBook ? `${current ? "Switch" : "Match"} to “${pickedBook.title}”` : "Pick a book"}
          </button>
        </div>
      </div>
    </Dialog>
  );
}

function list(xs: string[]): string {
  return xs.length < 2 ? xs.join("") : `${xs.slice(0, -1).join(", ")} and ${xs[xs.length - 1]}`;
}
