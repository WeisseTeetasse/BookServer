// Small factories for API objects (shapes from api/openapi.yaml). Titles and
// names are made up; nothing here is real book text.
import type { Book, BookPage, BookSummary, Job } from "../api/client";

let seq = 1000;

export function book(p: Partial<BookSummary> = {}): BookSummary {
  const id = p.id ?? ++seq;
  return {
    id,
    uuid: `00000000-0000-4000-8000-${String(id).padStart(12, "0")}`,
    title: `Test Book ${id}`,
    authors: [{ id: 1, name: "Ada Example" }],
    status: "want",
    coverUrl: `/api/books/${id}/cover?v=1`,
    addedAt: "2026-12-01T10:00:00Z",
    ...p,
  };
}

export function fullBook(p: Partial<Book> = {}): Book {
  return { ...book(p), description: "<p>A made-up description.</p>", files: [], ...p } as Book;
}

export function page(items: BookSummary[], total = items.length, offset = 0): BookPage {
  return { items, total, offset };
}

export function job(p: Partial<Job> = {}): Job {
  return {
    id: ++seq,
    kind: "import",
    status: "running",
    progress: 0,
    createdAt: "2026-12-17T09:00:00Z",
    ...p,
  };
}
