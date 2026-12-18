// Copying text to the clipboard. navigator.clipboard exists only in secure
// contexts (HTTPS or localhost); the server is opened over plain http on the
// home network, where it is undefined. There the text is copied the old way:
// a hidden textarea, selected, and document.execCommand("copy"). Call this
// straight from the click handler, before any await, so the browser still
// counts it as the user's action.

/** Copies `text`; resolves true when the browser says it was copied. */
export async function copyText(text: string): Promise<boolean> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // fall through to the old way
    }
  }
  return copyWithTextarea(text);
}

function copyWithTextarea(text: string): boolean {
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.setAttribute("readonly", "");
  // Off screen, and 16 px so iOS does not zoom in.
  ta.style.cssText = "position:fixed;top:0;left:-9999px;opacity:0;font-size:16px";
  const active = document.activeElement as HTMLElement | null;
  document.body.appendChild(ta);
  ta.select();
  ta.setSelectionRange(0, text.length);
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  ta.remove();
  active?.focus?.();
  return ok;
}
