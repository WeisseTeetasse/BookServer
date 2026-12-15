# Hardcover

Code: `server/internal/hardcover`. API: the `hardcover` tag in `api/openapi.yaml`.

## How it works

- **Token** is stored in the `settings` table (`hardcover.token`), set with
  `PUT /api/hardcover/token`, never returned (only `tokenHint`). Setting it
  starts a `hardcover.refresh` job, which checks it.
- **Cache.** Lists, list books, reading statuses/ratings and book details
  live in `hc_*` tables (migration `20261215130000_hardcover.sql`). The API
  reads only the cache. `hardcover.refresh` runs every 30 minutes as a quick
  sync (lists, plus only lists and statuses that changed: about 3 requests
  when nothing changed, ~150 a day) and every 6 hours as a full sync, which
  also picks up books removed on Hardcover. `POST /api/hardcover/refresh`
  runs a full sync now.
- **Matching.** `hardcover.match` jobs look a library book up by ISBN
  (editions), then search by title, then title + author. Candidates are
  scored (`match.go`): title 60 %, author 30 %, year and popularity 5 % each,
  with penalties for study guides, adaptations and omnibuses. Confident
  matches (`auto`) set `books.hardcover_id`; uncertain ones wait as `review`.
  New books are matched about 10 s after a `library` event with
  `action: "added"`, so importers need nothing Hardcover-specific.
  `PUT /api/hardcover/matches/{bookId}` records the user's decision
  (`confirmed` / `rejected`), which later runs keep.
- **Search** (`GET /api/hardcover/search`) is the one live call during a
  request; cached a day; ISBN queries look up the edition.
- **Events:** `hardcover` with `what` = status | lists | userBooks | matches,
  plus `library` `updated` when a match links a book.

## Decisions (owner, 2026-12-15)

- Confident matches are linked automatically; only uncertain ones go to the
  review queue.
- Applying Hardcover metadata (cover, description, series, …) to library
  books is not done here. It belongs to the Phase 2 metadata review chunk,
  which builds on `hc_matches` and the cached `hc_books`.
- Sync every 30 minutes (quick), full every 6 hours.

## Where the ISBN comes from

1. `books.isbn`, which the import chunk fills from the EPUB's OPF metadata
   (`dc:identifier`, e.g. `urn:isbn:…` or `opf:scheme="ISBN"`).
2. The ISBNs printed inside the book: `internal/isbnscan` reads the first 8
   and last 4 documents of the EPUB's reading order (copyright page, back
   matter) and returns checksum-valid ISBNs, those labelled as the ebook's
   first. Matching looks all of them up. When the metadata had no ISBN, the
   printed one (preferably the one that matched) is stored in `books.isbn`.
   The import chunk can call `isbnscan.Scan` at import time too.

**Priority (owner, 2026-12-15):** a match through an ISBN printed in the
book ranks above everything else, including a match through the metadata
ISBN (which conversion tools often get wrong) and any search result; it is
linked automatically. The one exception: when neither the title nor the
author fits at all, the ISBN likely belongs to another book (an ad in the
back matter, a reused or mistyped number), so that match goes to review.

Many EPUBs have no ISBN, or carry the print edition's or a wrong one, so the
ISBN is only the first try: the title and author search runs as well, and an
ISBN hit whose title and author do not fit goes to review instead of being
linked.

## Limits (from Hardcover's response headers, 2026-12)

60 requests a minute with bursts of 10, and **5000 a day**. The client
spaces requests at 55/min, retries 429s, lets interactive calls go ahead of
background jobs, and stops background work when fewer than 250 daily
requests remain. Matching costs 1 to 4 requests a book, so a large first
import matches about 1000 to 1500 books a day.

## API facts (checked live)

- Endpoint `https://api.hardcover.app/v1/graphql`, header
  `Authorization: Bearer <token>`. Introspection works.
- `me` returns an array. Query depth is limited, so lists and statuses carry
  only `book_id`s and details come from one batched `books` query.
- `search(query:, query_type: "Book", per_page:, page:) { results }`:
  `results.hits[].document` (id is a string; `contributions[]` with roles;
  `compilation`; `featured_series`). Search ranks title-only queries better
  than title + author.
- `status_id`: 1 want, 2 reading, 3 read, 4 paused, 5 dnf, 6 ignored.
  `user_book_reads.progress` is a percentage.

## For Phase 2 (two-way sync)

Write mutations, as introspected:

| Mutation | Arguments | Returns |
|---|---|---|
| `insert_user_book` | `object: UserBookCreateInput!` (`book_id`, `status_id`, `rating`, `edition_id`, `date_added`, …) | `{ id error user_book }` |
| `update_user_book` | `id: Int!, object: UserBookUpdateInput!` | `{ id error user_book }` |
| `delete_user_book` | `id: Int!` | |
| `insert_user_book_read` | `user_book_id: Int!, user_book_read: DatesReadInput!` (`started_at`, `finished_at` as dates, `progress`, `progress_pages`, `edition_id`) | `{ id }` |
| `update_user_book_read` | `id: Int!, object: DatesReadInput!` | |
| `insert_list` / `insert_list_book` / `delete_list_book` | `object: ListInput!` / `{list_id, book_id, position}` / `id` | `{ id }` |

`upsert_user_book_reads` without read ids returned no error but changed
nothing; use `update_user_book_read` with the read's id. `hc_user_books`
keeps `user_book_id` for updates and `remote_updated_at` for conflict
checks against `reading_states.updated_at`.

## Testing

```sh
cd server && go test ./internal/hardcover            # mock server, no network
HARDCOVER_TOKEN=$(cat ../../.secrets/hardcover.token) go test ./internal/hardcover -run Live -v
```

The live test is read only and uses about ten requests. The token lives in
`BookServer/.secrets/hardcover.token` on the Mac (outside git). Its account
is a test account that may be changed freely.
