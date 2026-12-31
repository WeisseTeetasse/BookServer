// The bars of the look back: one a day from start to finish, or one a week for
// a read so long that days would be hairlines.
import { fmtMinutes, type BookStats } from "../api/bookpage";

export type Bar = { from: string; to: string; pages: number; minutes: number; height: number; longest: boolean };

/** From this many days on, a bar is a week. */
export const WEEKS_FROM = 93;
/** Short days stay visible (percent of the tallest bar). */
const LOWEST = 6;

const DAY = 86_400_000;
const num = (d: string) => Date.parse(`${d}T00:00:00Z`);
const str = (t: number) => new Date(t).toISOString().slice(0, 10);

export function barsOf(lb: NonNullable<BookStats["lookBack"]>, from: string, to: string): Bar[] {
  const start = num(from);
  const days = Math.round((num(to) - start) / DAY) + 1;
  const step = days >= WEEKS_FROM ? 7 : 1;
  const bars: Bar[] = Array.from({ length: Math.ceil(days / step) }, (_, i) => ({
    from: str(start + i * step * DAY),
    to: str(start + (Math.min((i + 1) * step, days) - 1) * DAY),
    pages: 0,
    minutes: 0,
    height: 0,
    longest: false,
  }));
  for (const d of lb.days) {
    const b = bars[Math.floor((num(d.day) - start) / DAY / step)];
    if (!b) continue;
    b.pages += d.pages;
    b.minutes += d.minutes;
    b.longest ||= d.day === lb.longestDay.day;
  }
  const size = (b: Bar) => (lb.timed ? b.minutes : b.pages);
  const most = Math.max(...bars.map(size), 1);
  for (const b of bars) if (b.pages || b.minutes) b.height = Math.max(LOWEST, Math.round((size(b) / most) * 1000) / 10);
  return bars;
}

export function barLabel(b: Bar, timed: boolean): string {
  const pages = b.pages > 0 && `${b.pages} ${b.pages === 1 ? "page" : "pages"}`;
  return [timed && b.minutes > 0 && fmtMinutes(b.minutes), pages].filter(Boolean).join(" · ") || (b.minutes > 0 ? "Opened" : "Not read");
}

/** "12 A LANTERN ON THE QUAY" as "A Lantern on the Quay"; other titles stay as they are. */
export function chapterName(title: string): string {
  if (title !== title.toUpperCase() || title === title.toLowerCase()) return title;
  const small = /^(a|an|and|at|by|for|from|in|of|on|or|the|to|with)$/;
  return title
    .replace(/^\d+[.:]?\s+(?=\S)/, "")
    .toLowerCase()
    .split(" ")
    .map((w, i) => (i > 0 && small.test(w) ? w : w.replace(/\p{L}/u, (c) => c.toUpperCase())))
    .join(" ");
}
