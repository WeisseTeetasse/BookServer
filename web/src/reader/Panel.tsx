// The shell of the reader's panels (contents, search, highlights, settings)
// and its dialogs, so that all parts look alike.
import { type ReactNode, useEffect, useRef } from "react";
import { useReader } from "./context";
import { ReaderIcon } from "./icons";

/** The close button of a panel. */
export function PanelClose() {
  const { openPanel } = useReader();
  return (
    <button type="button" className="reader-ib" aria-label="Close panel" onClick={() => openPanel(null)}>
      <ReaderIcon name="x" />
    </button>
  );
}

/**
 * A panel beside the page; on a phone a sheet from the bottom. `lead` goes
 * before the title (the cover in the contents). The body scrolls.
 */
export function Panel({ side, title, lead, children }: {
  side: "left" | "right";
  title: string;
  lead?: ReactNode;
  children: ReactNode;
}) {
  return (
    <aside className={`reader-panel reader-glass reader-panel-${side}`} aria-label={title}>
      <div className="reader-ph">
        {lead}
        <h2>{title}</h2>
        <PanelClose />
      </div>
      {children}
    </aside>
  );
}

/** A dialog in the middle of the window, over a shade. A click beside it closes it. */
export function Dialog({ label, onClose, children }: { label: string; onClose(): void; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // The keys belong to the dialog until it closes; then back to where they were.
    const before = document.activeElement as HTMLElement | null;
    if (!box.current?.contains(document.activeElement)) box.current?.focus();
    return () => before?.focus?.();
  }, []);
  return (
    <div
      className="reader-shade"
      data-reader-ui
      onClick={(e) => e.target === e.currentTarget && onClose()}
      // A press beside the box keeps the focus, and so the keys, in the dialog.
      onMouseDown={(e) => e.target === e.currentTarget && e.preventDefault()}
      // Keys pressed here are not for the page behind.
      onKeyDown={(e) => {
        e.stopPropagation();
        if (e.key === "Escape") onClose();
      }}
    >
      <div className="reader-dlg" role="dialog" aria-modal="true" aria-label={label} tabIndex={-1} ref={box}>
        {children}
      </div>
    </div>
  );
}
