// A popover anchored to a button, and a modal dialog. Both close on Escape
// and on a click outside.
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";

/**
 * Runs `reset` when the component is hidden (a kept Library tab going out of
 * view: effects of a hidden <Activity> are cleaned up) or goes away. For
 * transient UI that must not come back with the tab: an open popover or
 * dialog, a selection. `reset` must not change between renders (a state
 * setter or a stable callback); on mount there is nothing to reset yet.
 */
export function useOnHide(reset: () => void) {
  useEffect(() => reset, [reset]);
}

export function Popover({
  anchor,
  onClose,
  children,
  width = 300,
  className = "",
}: {
  anchor: HTMLElement | null;
  onClose: () => void;
  children: ReactNode;
  width?: number;
  className?: string;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);

  useLayoutEffect(() => {
    if (!anchor) return;
    const place = () => {
      const r = anchor.getBoundingClientRect();
      const h = ref.current?.offsetHeight ?? 0;
      const left = Math.max(10, Math.min(r.left, window.innerWidth - width - 10));
      const below = r.bottom + 8 + h <= window.innerHeight - 10;
      setPos({ left, top: below ? r.bottom + 8 : Math.max(10, r.top - 8 - h) });
    };
    place();
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    return () => {
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
    };
  }, [anchor, width]);

  useEffect(() => {
    const onDown = (e: PointerEvent) => {
      const t = e.target as Node;
      if (!ref.current?.contains(t) && !anchor?.contains(t)) onClose();
    };
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("pointerdown", onDown, true);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown, true);
      document.removeEventListener("keydown", onKey);
    };
  }, [anchor, onClose]);

  return createPortal(
    <div
      ref={ref}
      className={`pop ${className}`}
      role="dialog"
      style={{ width, left: pos?.left ?? -9999, top: pos?.top ?? 0, visibility: pos ? "visible" : "hidden" }}
    >
      {children}
    </div>,
    document.body,
  );
}

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/** Open modal dialogs, newest last: only the newest handles keys (dialogs are not nested in this UI). */
const open: HTMLElement[] = [];

/**
 * A modal dialog (BS-61): focus moves in (the element marked `data-autofocus`
 * or `autoFocus`, else the first control), Tab and Shift+Tab stay inside,
 * the rest of the page is inert (no focus, no clicks, hidden from assistive
 * tech), Escape closes it, and focus goes back to where it was.
 * `role="alertdialog"` is for a destructive decision: give the safe button
 * `data-autofocus`.
 */
export function Dialog({
  title,
  label,
  onClose,
  children,
  wide,
  role = "dialog",
}: {
  title: ReactNode;
  /** The accessible name, when the title is not plain text. */
  label?: string;
  onClose: () => void;
  children: ReactNode;
  wide?: boolean;
  role?: "dialog" | "alertdialog";
}) {
  const ref = useRef<HTMLDivElement>(null);
  // Where the focus was before the dialog (taken while rendering, before an autoFocus inside moves it).
  const [opener] = useState(() => document.activeElement as HTMLElement | null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;

  useEffect(() => {
    const dlg = ref.current!;
    const back = dlg.parentElement!;
    open.push(dlg);

    // Everything else on the page is inert while the dialog is open.
    const made: HTMLElement[] = [];
    for (const el of Array.from(document.body.children) as HTMLElement[]) {
      if (el === back || el.hasAttribute("inert") || el.hasAttribute("data-above-dialogs") || el.tagName === "SCRIPT") continue;
      el.setAttribute("inert", "");
      el.setAttribute("aria-hidden", "true");
      made.push(el);
    }

    if (!dlg.contains(document.activeElement)) {
      const first = dlg.querySelector<HTMLElement>("[data-autofocus]") ?? dlg.querySelector<HTMLElement>(FOCUSABLE) ?? dlg;
      first.focus();
    }

    const onKey = (e: KeyboardEvent) => {
      if (open.at(-1) !== dlg) return;
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        closeRef.current();
      } else if (e.key === "Tab") {
        const items = Array.from(dlg.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((x) => !x.closest("[inert]"));
        if (items.length === 0) {
          e.preventDefault();
          dlg.focus();
          return;
        }
        const first = items[0];
        const last = items[items.length - 1];
        const at = document.activeElement;
        if (e.shiftKey && (at === first || !dlg.contains(at))) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && (at === last || !dlg.contains(at))) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    document.addEventListener("keydown", onKey, true);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      open.splice(open.indexOf(dlg), 1);
      for (const el of made) {
        el.removeAttribute("inert");
        el.removeAttribute("aria-hidden");
      }
      if (opener && opener.isConnected && opener !== document.body) opener.focus({ preventScroll: true });
    };
  }, []);

  return createPortal(
    <div className="dlg-back" onPointerDown={(e) => e.target === e.currentTarget && onClose()}>
      <div
        ref={ref}
        className={`dlg ${wide ? "dlg-wide" : ""}`}
        role={role}
        aria-modal="true"
        aria-label={label ?? (typeof title === "string" ? title : undefined)}
        tabIndex={-1}
      >
        <h2>{title}</h2>
        {children}
      </div>
    </div>,
    document.body,
  );
}
