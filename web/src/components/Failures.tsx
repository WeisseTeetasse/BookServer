import { createPortal } from "react-dom";
import { useFailures } from "../state/failures";
import { Icon } from "../library/icons";

/**
 * What did not work, below the top bar. It stays until dismissed, tried
 * again or done after all: a message that leaves by itself is easily missed.
 * Directly in the body and marked `data-above-dialogs`, so an open dialog
 * does not make it inert.
 */
export function Failures() {
  const list = useFailures((s) => s.list);
  const dismiss = useFailures((s) => s.dismiss);
  return createPortal(
    <div className="failures" data-above-dialogs="">
      {list.map((f) => (
        <div key={f.title} className="failure glass" role="alert">
          <Icon name="alert" size={18} />
          <div className="failure-t">
            <b>{f.title}</b>
            <small>{f.text}</small>
          </div>
          {f.retry && (
            <button
              type="button"
              className="failure-again"
              onClick={() => {
                dismiss(f.title);
                f.retry?.();
              }}
            >
              Try again
            </button>
          )}
          <button type="button" className="failure-x" onClick={() => dismiss(f.title)} aria-label="Dismiss">
            <Icon name="x" size={14} stroke={2.3} />
          </button>
        </div>
      ))}
    </div>,
    document.body,
  );
}
