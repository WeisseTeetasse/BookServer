// Small date helpers the home widgets share.

/** "today", "yesterday", "3 days ago", "2 weeks ago", or a date. */
export function daysAgo(iso?: string | null): string {
  if (!iso) return "";
  const then = new Date(iso);
  const now = new Date();
  const d0 = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const days = Math.round((d0(now) - d0(then)) / 86_400_000);
  if (days <= 0) return "today";
  if (days === 1) return "yesterday";
  if (days < 14) return `${days} days ago`;
  if (days < 60) return `${Math.round(days / 7)} weeks ago`;
  return then.toLocaleDateString(undefined, { day: "numeric", month: "short", year: then.getFullYear() === now.getFullYear() ? undefined : "numeric" });
}

/** "45 min" or "3 h 20 min". */
export function duration(minutes: number): string {
  if (minutes < 60) return `${minutes} min`;
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  return m ? `${h} h ${m} min` : `${h} h`;
}

/** "12 Dec" style day for a YYYY-MM-DD date. */
export function shortDay(date: string, withYear = false): string {
  const [y, m, d] = date.split("-").map(Number);
  return new Date(y, m - 1, d).toLocaleDateString(undefined, { day: "numeric", month: "short", year: withYear ? "numeric" : undefined });
}
