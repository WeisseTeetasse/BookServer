// The window a note is written in: the highlighted words and a text box.
import { useRef, useState, type KeyboardEvent } from "react";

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
  const box = useRef<HTMLDivElement>(null);
  const changed = text.trim() !== note.trim();
  const save = () => !saving && onSave(text.trim() || null);

  // Keys typed here are not for the reader (arrows, space, Escape).
  const onKey = (e: KeyboardEvent) => {
    e.stopPropagation();
    if (e.key === "Escape") onClose();
    else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) save();
    else if (e.key === "Tab") {
      // Tab stays inside the window.
      const items = Array.from(box.current!.querySelectorAll<HTMLElement>("textarea, button:not(:disabled)"));
      const to = items.indexOf(document.activeElement as HTMLElement) + (e.shiftKey ? -1 : 1);
      if (to < 0 || to >= items.length) {
        e.preventDefault();
        items.at(to < 0 ? -1 : 0)?.focus();
      }
    }
  };

  return (
    // A tap beside the window closes it, but never throws typed words away.
    <div className="hl-shade" onKeyDown={onKey} onPointerDown={(e) => e.target === e.currentTarget && !changed && onClose()}>
      <div className="hl-dlg" role="dialog" aria-modal="true" aria-labelledby="hl-note-title" ref={box}>
        <h3 id="hl-note-title">Note</h3>
        <blockquote>{quote}</blockquote>
        <textarea autoFocus value={text} aria-label="Your note" placeholder="Your note" onChange={(e) => setText(e.target.value)} />
        {error && (
          <p className="hl-error" role="alert">
            {error}
          </p>
        )}
        <div className="hl-dlg-actions">
          <button type="button" className="hl-go" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="hl-go primary" disabled={saving} onClick={save}>
            {saving ? "Saving…" : "Save"}
          </button>
        </div>
      </div>
    </div>
  );
}
