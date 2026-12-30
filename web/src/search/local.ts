// What this UI has of its own to find: its pages, commands and widgets.
// The server searches the library and its settings; these are ranked on
// the same 0..1 scale as the server's hits (see `score`, a copy of the
// server's search.Score), so both mix in one list.
import type { IconName } from "../components/Icon";
import type { SettingInfo } from "../api/search";

/** Lower case, no accents, only letters and digits separated by single spaces. */
export function normalize(s: string): string {
  return s
    .normalize("NFD")
    .replace(/\p{Mn}/gu, "")
    .toLowerCase()
    .replace(/[^\p{L}\p{N}]+/gu, " ")
    .trim();
}

/** 1 same, .9 starts with, .8 words in order, .7 any order, .6 inside a word, 0 none. */
export function score(q: string, name: string): number {
  const qn = normalize(q);
  const nn = normalize(name);
  if (!qn || !nn) return 0;
  if (qn === nn) return 1;
  if (nn.startsWith(qn)) return 0.9;
  const qw = qn.split(" ");
  const nw = nn.split(" ");
  let j = 0;
  let inOrder = true;
  for (const w of qw) {
    const k = nw.findIndex((x, i) => i >= j && x.startsWith(w));
    if (k < 0) {
      inOrder = false;
      break;
    }
    j = k + 1;
  }
  if (inOrder) return 0.8;
  if (qw.every((w) => nw.some((x) => x.startsWith(w)))) return 0.7;
  if (nn.includes(qn)) return 0.6;
  return 0;
}

/** Best of a label (full score) and its other words (at most 0.55). */
export function scoreEntry(q: string, label: string, keywords: string[] = []): number {
  const s = score(q, label);
  if (s > 0) return s;
  let best = 0;
  for (const k of keywords) best = Math.max(best, Math.min(score(q, k), 0.55));
  return best;
}

export type Page = { id: string; label: string; to: string; icon: IconName; hint: string; keywords?: string[] };

export const PAGES: Page[] = [
  { id: "home", label: "Home", to: "/", icon: "home", hint: "Widgets and the landscape", keywords: ["start", "dashboard"] },
  { id: "library", label: "Library", to: "/library", icon: "books", hint: "Every book", keywords: ["books", "all books", "grid"] },
  { id: "authors", label: "Authors", to: "/library/authors", icon: "books", hint: "Library by author", keywords: ["writers"] },
  { id: "series", label: "Series", to: "/library/series", icon: "books", hint: "Library by series" },
  { id: "shelves", label: "Shelves", to: "/library/shelves", icon: "shelf", hint: "Your shelves and collections", keywords: ["collections", "lists"] },
  { id: "review", label: "Review", to: "/review", icon: "check", hint: "Duplicates and Hardcover matches waiting for you", keywords: ["duplicates", "matches", "queue"] },
  { id: "settings", label: "Settings", to: "/settings", icon: "gear", hint: "Kobo, Hardcover sync, Jobs, Activity, Server", keywords: ["preferences", "options", "setup"] },
  { id: "kobo", label: "Kobo", to: "/settings/kobo", icon: "ereader", hint: "Devices, sync link, KEPUB conversion, recent activity", keywords: ["ereader", "device", "kepub", "sync", "settings"] },
  { id: "jobs", label: "Jobs", to: "/settings/jobs", icon: "bolt", hint: "Background tasks, last and next runs", keywords: ["tasks", "progress", "schedule", "workers"] },
  { id: "activity", label: "Activity", to: "/settings/activity", icon: "list", hint: "What the server did: the log", keywords: ["log", "logs", "logging", "errors", "journal"] },
  { id: "server", label: "Server", to: "/settings/server", icon: "server", hint: "Memory, processor, storage, versions", keywords: ["memory", "ram", "cpu", "disk", "database", "version", "temperature", "uptime", "libraries"] },
  { id: "sync", label: "Hardcover sync", to: "/settings/hardcover", icon: "gear", hint: "Sync rules, preview, conflicts", keywords: ["settings", "hardcover", "sync", "rules", "preferences"] },
];

export type Action = { id: string; label: string; icon: IconName; hint: string; keywords?: string[] };

/** Commands; SearchBox carries them out. */
export const ACTIONS: Action[] = [
  { id: "upload", label: "Add books", icon: "upload", hint: "Upload EPUB or KEPUB files", keywords: ["upload", "import", "epub", "new book"] },
  { id: "arrange", label: "Arrange home", icon: "layout", hint: "Move, resize and add widgets", keywords: ["widgets", "layout", "customize", "edit home"] },
  { id: "hcsync", label: "Sync with Hardcover now", icon: "bolt", hint: "Send and take over changes", keywords: ["hardcover", "sync now", "push"] },
  { id: "hcfetch", label: "Fetch from Hardcover", icon: "bolt", hint: "Refresh shelves, lists and goals from Hardcover", keywords: ["hardcover", "refresh", "pull", "update"] },
  { id: "newshelf", label: "New shelf", icon: "shelf", hint: "Make a shelf", keywords: ["create shelf", "collection", "add shelf"] },
];

/** Where the default UI shows a setting. */
export function settingHref(s: SettingInfo): string {
  const anchor = `#setting-${s.key}`;
  switch (s.section) {
    case "hardcoverSync":
      return `/settings/hardcover${anchor}`;
    case "hardcoverMetadata":
      return `/review?metadata=1${anchor}`;
    case "kobo":
      return `/settings/kobo${anchor}`;
    case "logs":
      return `/settings/activity${anchor}`;
  }
}

/** Typed text asks for a search inside the books: `in:` or "quotes". */
export function textQuery(q: string): string | null {
  const t = q.trim();
  const m = /^in:\s*(.*)$/i.exec(t);
  if (m) return m[1].trim();
  if (t.includes('"')) return t;
  return null;
}
