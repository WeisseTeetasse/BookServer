// Query keys in one place, so the event stream and the hooks agree.
export const keys = {
  health: ["health"] as const,
  systemInfo: ["systemInfo"] as const,
  systemProcessor: ["systemProcessor"] as const,
  jobs: ["jobs"] as const,
  // One row per task (GET /jobs/tasks), patched and refetched on `job` events.
  jobTasks: ["jobTasks"] as const,
  // The runs going now (GET /jobs?status=running), for Settings > Jobs.
  runningJobs: ["jobTasks", "running"] as const,
  books: ["books"] as const,
  booksList: (params: object) => ["books", "list", params] as const,
  book: (id: number) => ["books", "detail", id] as const,
  // The book page's own data (feat/bookpage); under "books" so library events refresh it.
  bookStats: (id: number) => ["books", "bookpage", "stats", id] as const,
  ownReview: (id: number) => ["books", "bookpage", "review", id] as const,
  bookRelated: (id: number) => ["books", "bookpage", "related", id] as const,
  // The edit form and the cover picker (api/details.ts); not under "books" on purpose.
  bookDetails: (id: number) => ["bookDetails", id] as const,
  bookCovers: (id: number) => ["bookCovers", id] as const,
  pref: (key: string) => ["prefs", key] as const,
  review: ["review"] as const,
  // Under ["review"], so `review` events refetch both.
  reviewQueues: ["review", "queue"] as const,
  reviewQueue: (kinds: string, limit: number) => ["review", "queue", kinds, limit] as const,
  reviewCounts: ["review", "counts"] as const,
  // Hardcover (feat/review): everything under ["hardcover"] refetches on `hardcover` events.
  hardcover: ["hardcover"] as const,
  hcMatch: (bookId: number) => ["hardcover", "match", bookId] as const,
  upNext: (bookId: number) => ["hardcover", "up-next", bookId] as const,
  hcSearch: (q: string) => ["hardcover", "search", q] as const,
  hcMetadata: ["hardcover", "metadata"] as const,
  hcConflicts: ["hardcover", "sync-conflicts"] as const,
  // The sync preview compares every linked book, so it is not under
  // ["hardcover"]: a sync run sends one event per book, and the preview is
  // asked again only when the run ends (events.ts).
  hcSyncPreview: ["hcSyncPreview"] as const,
  kobo: ["kobo"] as const,
  koboActivity: ["kobo", "activity"] as const,
  // Server log: everything under ["logs"] refetches on `log` events.
  logs: ["logs"] as const,
  // Kobo highlights (feat/highlights): everything under ["highlights"] refetches on `highlights` events.
  highlights: ["highlights"] as const,
  // The web reader. Its book is under "books" (a replaced file is a library
  // event), its highlights under "highlights"; both keep
  // "reader" and the book's id there, which events.ts looks for. The place
  // follows `place` events.
  readerBook: (id: number) => ["books", "reader", id] as const,
  readerPlace: (id: number) => ["readerPlace", id] as const,
  readerHighlights: (id: number) => ["highlights", "reader", id] as const,
};
