// What was typed into the rating form, kept in this browser until it is
// saved or skipped. Every write gets a new revision, so a request clears
// only the draft it was made from: a draft written again later (the form
// opened again, another tab) stays, even with the same words (pass-3
// review, point 5).

/** What was typed, and the Hardcover review the form showed when it was typed. */
export type Draft = { rating: number; text: string; spoilers: boolean; hardcoverText: string; hardcoverSpoilers: boolean };

const draftKey = (bookId: number) => `bookserver.review-draft.${bookId}`;

type Stored = Draft & { rev?: string };

function readStored(bookId: number): Stored | undefined {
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
        rev: typeof d.rev === "string" ? d.rev : undefined,
      };
  } catch {
    // unreadable or storage is off: start from the server's values
  }
}

/** The kept draft and its revision (undefined: none, or kept before revisions). */
export function readDraft(bookId: number): { draft: Draft; rev?: string } | undefined {
  const s = readStored(bookId);
  if (!s) return undefined;
  const { rev, ...draft } = s;
  return { draft, rev };
}

/** Keeps d and returns its new revision. */
export function writeDraft(bookId: number, d: Draft): string {
  const rev = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
  try {
    localStorage.setItem(draftKey(bookId), JSON.stringify({ ...d, rev }));
  } catch {
    // storage is full or off: the form still works
  }
  return rev;
}

/** Drops the kept draft if it is still the one of revision rev. */
export function clearDraft(bookId: number, rev: string | undefined) {
  try {
    const s = readStored(bookId);
    if (s && s.rev === rev) localStorage.removeItem(draftKey(bookId));
  } catch {
    // storage is off: nothing was kept
  }
}
