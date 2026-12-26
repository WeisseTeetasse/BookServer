// Fullscreen like a video: the browser's own bars and the Mac's menu bar go
// away. Safari on the Mac and on the iPad can do this for a whole page (the
// iPad only with the webkit names before iPadOS 16.4). Safari on the iPhone can
// do it only for a <video>, so there the button is not offered; opening
// BookServer from the Home Screen is the way to read without Safari's bars.
// Works over plain http as well: fullscreen needs no secure context.
import { useCallback, useEffect, useState } from "react";

type FsDocument = Document & {
  webkitFullscreenEnabled?: boolean;
  webkitFullscreenElement?: Element | null;
  webkitExitFullscreen?: () => Promise<void> | void;
};
type FsElement = HTMLElement & { webkitRequestFullscreen?: () => Promise<void> | void };

const EVENTS = ["fullscreenchange", "webkitfullscreenchange"];

export function canFullscreen(d: Document = document): boolean {
  const doc = d as FsDocument;
  return !!(doc.fullscreenEnabled || doc.webkitFullscreenEnabled);
}

export function isFullscreen(d: Document = document): boolean {
  const doc = d as FsDocument;
  return !!(doc.fullscreenElement ?? doc.webkitFullscreenElement);
}

/** Must run inside a click or key press: browsers refuse it otherwise. */
export async function enterFullscreen(el: HTMLElement = document.documentElement): Promise<void> {
  const e = el as FsElement;
  if (e.requestFullscreen) await e.requestFullscreen();
  else await e.webkitRequestFullscreen?.();
}

export async function exitFullscreen(d: Document = document): Promise<void> {
  if (!isFullscreen(d)) return;
  const doc = d as FsDocument;
  if (doc.exitFullscreen) await doc.exitFullscreen();
  else await doc.webkitExitFullscreen?.();
}

/**
 * Whether this browser can go fullscreen, whether it is, and a switch. The
 * state follows the browser, so leaving by Esc, by the green button or by
 * Safari's own X on the iPad shows up here as well.
 */
export function useFullscreen(): { can: boolean; on: boolean; toggle(): void } {
  const [can] = useState(() => canFullscreen());
  const [on, setOn] = useState(() => isFullscreen());
  useEffect(() => {
    const changed = () => setOn(isFullscreen());
    for (const e of EVENTS) document.addEventListener(e, changed);
    return () => {
      for (const e of EVENTS) document.removeEventListener(e, changed);
    };
  }, []);
  const toggle = useCallback(() => {
    // A refusal (no click behind it, or a frame without permission) leaves the window as it is.
    void (isFullscreen() ? exitFullscreen() : enterFullscreen()).catch(() => {});
  }, []);
  return { can, on, toggle };
}
