// The window a note is written in: the highlighted words and a text box.
import { useState, type KeyboardEvent } from "react";
import { Dialog } from "./Panel";

export function NoteEditor({
  quote,
  note,
  saving,
  error,
  onSave,
  onClose,
}: {
  quote: string;
  /** The note there is, "" for a new one. */
  note: string;
  saving?: boolean;
  /** Why saving did not work; the typed text stays. */
  error?: string | null;
  onSave: (note: string | null) => void;
  onClose: () => void;
}) {
  const [text, setText] = useState(note);
  const changed = text.trim() !== note.trim();
  const save = () => !saving && onSave(text.trim() || null);

  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    // Escape is meant: it cancels also with words typed.
    if (e.key === "Escape") {
      e.stopPropagation();
      onClose();
    } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) save();
    else if (e.key === "Tab") {
      // Tab stays inside the window.
      const items = Array.from(e.currentTarget.querySelectorAll<HTMLElement>("textarea, button:not(:disabled)"));
      const to = items.indexOf(document.activeElement as HTMLElement) + (e.shiftKey ? -1 : 1);
      if (to < 0 || to >= items.length) {
        e.preventDefault();
        items.at(to < 0 ? -1 : 0)?.focus();
      }
    }
  };

  return (
    // A tap beside the window closes it, but never throws typed words away.
    <Dialog label="Note" onClose={() => !changed && onClose()}>
      <div onKeyDown={onKey}>
        <h3>Note</h3>
        <blockquote className="reader-hl-quote">{quote}</blockquote>
        <textarea
          className="reader-hl-note"
          autoFocus
          value={text}
          aria-label="Your note"
          placeholder="Your note"
          onChange={(e) => setText(e.target.value)}
        />
        {error && (
          <p className="reader-hl-error" role="alert">
            {error}
          </p>
        )}
        <div className="reader-hl-actions">
          <button type="button" className="reader-go" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="reader-go reader-primary" disabled={saving} onClick={save}>
            {saving ? "Saving…" : "Save"}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
