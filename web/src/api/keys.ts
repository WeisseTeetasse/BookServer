// Query keys in one place, so the event stream and the hooks agree.
export const keys = {
  health: ["health"] as const,
  jobs: ["jobs"] as const,
  books: ["books"] as const,
  booksList: (params: object) => ["books", "list", params] as const,
  book: (id: number) => ["books", "detail", id] as const,
  pref: (key: string) => ["prefs", key] as const,
  review: ["review"] as const,
  kobo: ["kobo"] as const,
};
