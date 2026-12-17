/** "just now", "5 min ago", "3 h ago", "2 days ago", then the date. */
export function ago(iso: string): string {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  if (s < 7 * 86400) return `${Math.round(s / 86400)} ${Math.round(s / 86400) === 1 ? "day" : "days"} ago`;
  return new Date(iso).toLocaleDateString();
}

/** "in 12 min", "in 3 h", or "soon" when it is due. */
export function until(iso: string): string {
  const s = (new Date(iso).getTime() - Date.now()) / 1000;
  if (s < 60) return "soon";
  if (s < 3600) return `in ${Math.round(s / 60)} min`;
  if (s < 86400) return `in ${Math.round(s / 3600)} h`;
  return new Date(iso).toLocaleString();
}

/** A run's length: "0.4 s", "12 s", "3 min 5 s". */
export function duration(fromIso?: string, toIso?: string): string | undefined {
  if (!fromIso || !toIso) return undefined;
  const s = (new Date(toIso).getTime() - new Date(fromIso).getTime()) / 1000;
  if (s < 10) return `${s.toFixed(1)} s`;
  const r = Math.round(s); // round once, so 119.6 s is "2 min 0 s", never "1 min 60 s"
  if (r < 60) return `${r} s`;
  const m = Math.floor(r / 60);
  return `${m} min ${r - m * 60} s`;
}
