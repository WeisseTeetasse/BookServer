// Colours for the Vista landscape, matched to the cover of the book shown.
// The server sends the cover's main colours (`coverPalette`); here each part of
// the picture takes the hue of one of them, but keeps the picture's own
// lightness and only a muted share of the colour, so the landscape follows
// the cover's scheme without turning into a copy of it.

type Lch = { l: number; c: number; h: number };

function toLinear(v: number) {
  return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
}

export function hexToOklch(hex: string): Lch | null {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex);
  if (!m) return null;
  const n = parseInt(m[1], 16);
  const r = toLinear(((n >> 16) & 255) / 255);
  const g = toLinear(((n >> 8) & 255) / 255);
  const b = toLinear((n & 255) / 255);
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const mm = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  const L = 0.2104542553 * l + 0.793617785 * mm - 0.0040720468 * s;
  const A = 1.9779984951 * l - 2.428592205 * mm + 0.4505937099 * s;
  const B = 0.0259040371 * l + 0.7827717662 * mm - 0.808675766 * s;
  return { l: L, c: Math.hypot(A, B), h: ((Math.atan2(B, A) * 180) / Math.PI + 360) % 360 };
}

const css = (l: number, c: number, h: number) => `oklch(${l.toFixed(3)} ${c.toFixed(3)} ${h.toFixed(1)})`;

export interface SceneColors {
  skyTop: string;
  skyBottom: string;
  far: string;
  mid: string;
  near: string;
  pines: string;
  water: string;
  sun: string;
  halo: string;
}

/** The default scene: warm, a little dusty. Used when there is no book or no colour. */
const BASE_HUE = 55;

/**
 * Picks a hue for each part of the landscape from the cover palette (most
 * prominent first). Grey covers keep the default warm hues.
 */
export function sceneColors(palette?: string[], fallback?: string): SceneColors {
  const all = (palette?.length ? palette : fallback ? [fallback] : [])
    .map(hexToOklch)
    .filter((x): x is Lch => x !== null);
  const vivid = all.filter((x) => x.c >= 0.035); // greys and near-whites carry no usable hue
  const at = (i: number) => vivid[Math.min(i, vivid.length - 1)];

  // Each part: [palette colour or none, target lightness, most chroma allowed].
  const part = (src: Lch | undefined, l: number, cap: number, share = 0.75) =>
    src ? css(l, Math.min(src.c * share, cap), src.h) : css(l, Math.min(cap, 0.03), BASE_HUE);

  const near = at(0);
  const mid = at(1);
  const far = at(2);
  const darkest = [...vivid].sort((a, b) => a.l - b.l)[0];
  const lightest = [...vivid].sort((a, b) => b.l - a.l)[0];
  // The sun: the most colourful colour if it is warm or vivid enough, else the usual orange.
  const accent = [...vivid].sort((a, b) => b.c - a.c)[0];
  const sunSrc = accent && accent.c >= 0.09 ? accent : undefined;

  return {
    skyTop: part(lightest, 0.93, 0.035, 0.6),
    skyBottom: part(lightest, 0.955, 0.03, 0.35),
    far: part(far, 0.85, 0.05),
    mid: part(mid, 0.75, 0.07),
    near: part(near, 0.6, 0.085),
    pines: part(darkest ?? near, 0.33, 0.06),
    water: part(lightest ?? far, 0.9, 0.035, 0.5),
    sun: sunSrc ? css(0.7, Math.min(Math.max(sunSrc.c, 0.13), 0.17), sunSrc.h) : "#ea7848",
    halo: sunSrc ? css(0.92, 0.05, sunSrc.h) : "#f8dcae",
  };
}
