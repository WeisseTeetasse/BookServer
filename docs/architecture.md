# Architecture

BookServer is one Go binary (API, background jobs, default web UI) plus a data
folder. The UI is a client of the API and nothing else, so another UI can
replace it without touching the server.

```
 browser UI (web/)  ──REST/JSON──▶  /api/*        (internal/api, generated from api/openapi.yaml)
                    ◀──SSE────────  /api/events   (internal/events)
                                        │
                     internal/jobs  ◀───┤  slow work runs here, reports progress as events
                     internal/store ◀───┘  SQLite (modernc, pure Go), goose migrations, sqlc queries
```

## Decisions (approved 2026-12-15)

| Topic        | Choice |
|--------------|--------|
| Users        | Single user. No accounts, no login, no user columns. |
| API          | REST + JSON. `api/openapi.yaml` is the source of truth; Go handlers (oapi-codegen, strict server) and the TS client types (openapi-typescript + openapi-fetch) are generated from it. |
| Live updates | One Server-Sent Events stream, `GET /api/events`, with `Last-Event-ID` replay. |
| Database     | SQLite through `modernc.org/sqlite` (no cgo, trivial cross-compile). One writer connection, a pool of readers, WAL. |
| Migrations   | goose, SQL files embedded in the binary, timestamped names, out-of-order allowed. |
| Queries      | sqlc for static queries; dynamic ones (filters, sorting) hand-written in `internal/store`. |
| Router       | Go standard library `net/http`. |
| Jobs         | Rows in SQLite, fixed worker pool in-process, resume after restart. |
| Web          | React, TypeScript, Vite, TanStack Query (cache, optimistic edits), TanStack Virtual (grids), React Router, Zustand (small UI state). |
| Deploy       | Cross-compiled on the Mac, UI embedded, `/opt/bookserver/bin/bookserver`, data in `/opt/bookserver/data`, systemd unit `bookserver` as user `bookserver`, port 8200. |

## Data folder

Everything the server writes is under one folder (`-data`, default `./data`;
`/opt/bookserver/data` on bookhost). Use `config.Paths`, never invent locations.

| Path                         | What |
|------------------------------|------|
| `bookserver.db`              | SQLite database (plus `-wal`/`-shm`) |
| `books/<uuid>/…`             | book files (EPUB, KEPUB); `book_files.path` is relative to the data folder |
| `covers/<uuid>/full.jpg`     | original cover |
| `covers/<uuid>/thumb.jpg`    | pre-made thumbnail for grids |
| `tmp/`                       | scratch for uploads and conversions, emptied at startup |
| `incoming/`                  | uploaded files waiting for their import job (kept across restarts) |
| `.lock`                      | prevents two servers on one folder |

## Contracts every feature follows

**Versions.** The release people see ("1.0") is the one line in
`server/VERSION`; raise it there for a new release. Every build also knows
its commit (`main.version`, set by `scripts/build.sh` and the Docker
workflow). Both are on Settings > Server.

**API first.** A new feature starts by adding its endpoints and schemas to
`api/openapi.yaml`, then `scripts/gen.sh`, then implementing the generated
interface methods in `internal/api`. Handlers only translate HTTP to feature
packages; logic lives in the feature package (e.g. `internal/importer`).

**Never block a request on slow work.** Start a job and return `202` with the
`Job`:

```go
// once, in cmd/bookserver/main.go
jm.Register("import", jobs.Kind{Title: "Import", Run: importer.Run})

// in a handler
job, err := s.Jobs.Enqueue(ctx, "import", "Importing 12 books", params)
```

Inside `Run`, call `r.Progress(fraction, message)` as often as you like
(throttled to 10 events/s and 1 DB write/s per job), return `ctx.Err()` when
cancelled. A job interrupted by a restart runs again from the start, so
handlers must be safe to repeat (idempotent).

**Tell the UI what changed.** After changing books, publish
`s.Events.Publish("library", api.LibraryEvent{Action: "updated", BookIds: ids})`.
The web client invalidates the matching queries; it never polls.

**Log what happens** with `log/slog`: a readable sentence plus a unique
`code` (see `docs/logging.md`). Lines go to the journal and to the app's
log page.

**Tests.** New code ships with tests for that code (a new endpoint also
gets its line in the API contract test). Run only the tests of what you
touched (`scripts/test.sh go ./internal/<pkg>/...`, `scripts/test.sh web
src/<area>`); the full suite only on demand. Rules and layout:
[testing.md](testing.md).

**Schema changes** go in a new file
`server/internal/store/migrations/<UTC timestamp>_<name>.sql` with
`-- +goose Up` / `-- +goose Down`. Queries go in `internal/store/queries/*.sql`,
then `scripts/gen.sh`.

**Stable ids.** Tables whose ids leave the server (books, authors, series,
shelves, review items, Kobo devices, highlights, jobs) use `INTEGER PRIMARY
KEY AUTOINCREMENT`, so a deleted id never comes back and a late action on it
cannot hit a new row; do the same for new tables of that kind.
`books.cover_serial` keeps the highest cover version a book ever had, so
cover versions (and their immutable URLs) stay unique per book.

**Web.** Components read data through hooks in `web/src/api/hooks.ts`
(TanStack Query). The event stream (`web/src/api/events.ts`) patches or
invalidates the cache. No business rules in the UI: if a screen needs a
computed value, the API provides it.

## Import (feat/import)

`POST /api/uploads` streams the files of a multipart upload into
`incoming/<batch>/` (hashing them on the way), writes a manifest and queues
one `import` job; the response is that job. The job
(`internal/importer`) reads each EPUB with `internal/epub`, cleans the
description (`internal/htmlclean`), checks for duplicates (an identical file
is skipped; a book with the same ISBN, or the same title and first author, is
imported and queued for review unless `duplicates=add`),
stores the cover and a 360x540 thumbnail with its dominant colour
(`internal/covers`), files the book as `books/<uuid>/<title>.epub` and writes
it to the database in one transaction. Added books go out as `library`
events in batches. A rerun after a restart reports the books this upload
already added as imported: a book's UUID is derived from its upload and file
hash, so another upload of the same file reports a duplicate instead. Leftover
batches of cancelled jobs are swept after a day. The `thumbnails` job rebuilds
every thumbnail and bumps `cover_version`.

EPUB subjects are not turned into tags (Hardcover provides genres).

## Review queue

`review_items` is the one queue of things waiting for the user's decision,
whatever produced them (`duplicate` from import, `hardcover.match` from
Hardcover). `internal/review`: a feature registers its kind with
`Queue.Register(kind, review.Kind{Actions, Resolve})`, adds items with
`review.AddTx(ctx, q, item)` inside its own transaction (then
`Queue.Added(ids...)`), and removes them with `review.RemoveTx` /
`Queue.Resolved(ids...)`. Each kind keeps its details in its own tables.
API: `GET /review`, `POST /review/{itemId}/resolve` `{action, choice?}`,
event `review`. Web: `web/src/api/review.ts`, the one-at-a-time screen at
`/review` (`web/src/review/`), the "Review" entry with its count in the top
bar (shown while something waits) and the `review` home widget.

**Books to rate** (kind `reading.rate`, owner, 2026-12-19). A Kobo reporting
a change to "Finished" makes the book Read (finish date = the Kobo's time of
finishing) and, in the same transaction, adds this item. Marking a book Read by hand or
on Hardcover does not. It is answered with `PUT /books/{id}/review` (stars
needed, text optional), or resolved with `skip`. `Queue.CloseRated`, called
after every reading state change, drops it once the book was rated elsewhere
or is no longer Read. How the review reaches Hardcover: docs/hardcover.md,
"Reviews written here".

**Rereads** (kind `reading.reread`, owner, 2026-12-22). A Read or DNF book was
open on a Kobo for longer: is it being read again? See "Looks" below.
`ReviewItem.look` says since which day and for how long.

| Kind | Reason | Actions |
|------|--------|---------|
| `duplicate` | `sameIsbn`, `sameTitleAuthor` | `keepOld`, `replaceOld`, `keepBoth` |
| `hardcover.match` | `uncertain`, `notFound` | `link` (choice = Hardcover book id), `noMatch` |
| `hardcover.gone` | `merged`, `deleted` | `link` (choice = Hardcover book id), `keep` |
| `reading.rate` | `hardcoverChanged` or none | `skip` |
| `reading.reread` | none | `reread`, `justLooking` |

A new kind needs a register call on the server and a view in
`web/src/review/ReviewPage.tsx` (the page shows only kinds it knows).

Web: `web/src/api/uploads.ts` (`useUploadBooks`, `uploadBooks` with byte
progress, `filesFromDrop` for dropped folders) and `web/src/state/uploads.ts`
(uploads still sending).

## Shelves (feat/shelves)

Two kinds, one table (`shelves`):

- **manual**: the books put on it (`shelf_books`), in the shelf's own order
  (`position`, `sort=shelf`).
- **smart**: a saved library filter (`shelves.filter`, JSON with the same
  fields as `listBooks`: `q`, `status`, `authorId`, `seriesId`, `shelfId`,
  `minRating`, `language`, `addedWithinDays`, `hardcoverListId`). Always up to date; a smart
  shelf may refer to another shelf (loops match nothing).

Every book list takes `shelfId` for either kind (`internal/store/shelves.go`
resolves it into SQL), so a new library filter is a new smart-shelf field
too: add it to `BookListQuery`, `bookFilter`, `ShelfFilter` (store and API)
and the `listBooks`/`getLibraryCounts` parameters. Each shelf also keeps
the sort it is shown in (`sort`, `sort_order`); `hardcover_list_id` is
reserved for mirroring a Hardcover list later.

API: `GET/POST /shelves`, `PUT /shelves/order`, `GET/PATCH/DELETE
/shelves/{id}`, `POST /shelves/{id}/books` (add), `/books/remove`,
`/books/move` (reorder), `GET /books/{id}/shelves`, `GET /library/languages`.
`GET /shelves` also returns the four reading statuses as built-in shelves.
Event `shelves`; the web client keeps shelf queries under `["books", ...]`,
so `library` events refresh smart shelves as books change, and `hardcover`
events with `what: lists` those that follow a Hardcover list (`hc_list_books`,
only the books in the library, matched by their Hardcover link).

Kobo: every shelf, smart ones included (their current matches), goes to
every Kobo as a collection, one way. A collection names only the books that
Kobo has: one whose KEPUB is still being made joins when it is sent, one
removed on the Kobo drops out.

Web: `web/src/api/shelves.ts`, `web/src/library/ShelvesPage.tsx` (Shelves
tab at `/library/shelves`, shelf page `/shelves/:id`, selection bar, the
book page's shelves), `ShelfParts.tsx` (cover spread, picker, editor),
`selection.ts` (multi-select in `CoverGrid`).

**Stats pages.** `/stats` has seven pages (month, recap, year, habits, books,
taste, goal), each answered by one `GET /api/stats/...` in
`internal/home/sections.go`. All of them, the Stats widget and the streak work
from the same picture of everything read, `library` in `home/library.go`:
every book of the library and of the Hardcover shelves with its latest read,
and the logged pages and Kobo minutes per book and day.
- The picture takes a Raspberry Pi about 70 ms to make, so `library` keeps the
  last one for as long as nothing was written to the database
  (`store.Version`, SQLite's `data_version`) and the day is the same. It needs
  no telling when something changes. It is shared: never change what it holds.
- Links to a Stats page fetch its answer when the mouse rests on them or a
  finger touches them (`stats/ahead.ts`), so the page opens with its figures.
- Charts of many covers use `size=small` (`Bk`'s `many`), made with every
  thumbnail and once at start for older covers (`covers.FillSmall`). Covers
  do not fade in there: hundreds of fades at once keep Safari busy.
- Pages of a day come from the reading log only. Daily logging counts as
  steady from the first day that starts 60 days with reading on at least 30
  (`steadySince`). Before that, the pages of a finished book are spread over
  its days and always reported apart (`estimatedPages`); the calendar shows
  such books on their first and last day.
- Listened books count as books, never as pages. Who decides, in this order:
  the owner (`PUT /api/stats/listened`, table `listened_books`, kept by
  library and Hardcover id), an audiobook edition on Hardcover
  (`hc_user_books.audio`), then a guess: begun since the logging is steady,
  finished, and under a tenth of the pages and under 15 Kobo minutes logged.
- Genres and moods are Hardcover's `cached_tags`, asked for with the other
  details of a book (`hc_books.genres` NULL: not asked yet).
- Times of day (`spans` in `sections.go`) come from the syncs: a report has
  the minutes since the last one and the second the book was last read, so
  the reading ended there. Compared with a Kobo's own list over five days,
  the ends agree to a second and 96% of the time read matches. Several
  sittings without Wi-Fi arrive as one that ends with the last. For the time
  before the syncs, the import of KoboReader.sqlite reads the opened and
  closed events into `kobo_sessions` (`kobo/sessions.go`; importing again
  adds only new ones); they replace the reports of the same book they
  overlap, and take their time off the reports of others. The web reader's
  reports count too, and those of deleted books stay. Reading one book on
  within a minute is the same sitting. Hardcover's journal is not used: it
  has the time of a post and no duration.

**Look back.** A Read book's page shows its highlights, a few figures and
its days as bars (`web/src/library/LookBack.tsx`; `lookBack` in
`GET /api/books/{id}/stats`, `home/lookback.go`). The days come from the kept
picture above, so the page asks the database for nothing more. The reading time
is the larger of the Kobo's running total and the logged minutes from start to
finish: the total begins when the book is first sent, the log may be older (an
import). Times that cannot be all of the reading (more than 2 pages a minute,
or under half of the pages logged) are not shown, and the days then count
pages. The speed is that of the whole book: by the day, pages (synced later,
listened to) and minutes often do not belong together. More than half again as
fast as usual means that part of it was not read on the Kobo; no speed then. The details are in the cover's
strongest colour (`palette.Accent`), worked out once per cover next to the
palette and stored in `cover_palettes.accent`.

**Home widgets.** The widget board, its layout storage and how to add a
widget are described in [widgets.md](widgets.md).

## Search (feat/search)

**By name** (`GET /search?q=`, `internal/search`): books (title, subtitle,
authors, series, ISBN with or without dashes, tags), authors, series,
shelves, the reading statuses and every server setting, in groups ranked
best first. Books and names use two FTS5 tables in the library database
(`books_fts`, `names_fts`, migration `20261216190000_search.sql`) that
triggers keep current, so no feature has to tell search about changes.
Every typed word matches as a word prefix, ignoring case and accents. Each
hit has a `score` (1 exact name ... 0.4 found in another field); the web UI
ranks its own pages, commands and widgets (`web/src/search/local.ts`) on
the same scale and mixes them in. Settings are listed in
`internal/search/settings.go` (key `<section>.<field>`); a new setting
gets a line there, and the web UI an element with
`id="setting-<key>"` (search links to `#setting-<key>`, which scrolls to
it and marks it).

**Inside the books** (`GET /search/text?q=`, `GET /books/{id}/text-search?q=`,
`internal/content`): the plain text of every EPUB, page by page (the
files of the reading order; titles from the table of contents), in a
contentless FTS5 index in its own file `content.db` in the data folder
(not in the library database, so backups stay small; delete it any time and
it is rebuilt). Only the index is stored; passages are cut from the EPUB
when shown. `content.Service` watches `library` events and queues
`contentindex` jobs for new or changed EPUBs (bump `content.Version` when
the extraction changes, to re-read every book). Words must all be on one
page; "quoted words" are a phrase; the last word is a prefix while typed.
Results: one row per book (chapters with matches, two best passages), so a
common word gives one row per book, not thousands of hits.

Speed (pass 5): a book ranks by bm25 of its three best pages, but a query
on more than half of all pages is not scored at all (FTS5 already gives
such words an IDF of 1e-6, and scoring costs ten times the finding); those
books come with the most matching chapters first, their longest matching
chapters as passages. A last word being typed that is on more than half
of all pages is a whole word, not a prefix ("the" does not widen to
then/there/their...). `Index.Books` keeps only each book's four best pages
and keeps the ranked list for two minutes (four queries, dropped when the
index changes), so the next 30 books do not search again; passages stop
reading chapters once both are cut. One book's search asks FTS5 for the
book's run of rows (`rowid BETWEEN`), never `rowid IN (...)`, which runs
the whole match once per page. A request the client drops stops its
SQLite query (modernc interrupts on context cancel) and the passage
reading. Prefixes that are not words ("th", "wa") still widen to every
word they start and stay the slow case.

Cost, measured 2026-12-16 on 117 novels (256 MB of EPUBs, 100 MB of
text): index 46 MB (with the text stored it would be 150 MB), 33 s to read
every book on the Pi 4 server (283 ms per book, one core, 8 MB of memory),
searches 0.3 to 3 ms (a word in nearly every page: about 120 ms).
`cmd/contentbench -dir <folder> -out <file>` repeats the measurement.

Web: the field in the top bar (`web/src/search/SearchBox.tsx`, ⌘K or /; on
the library's books, authors and series tabs, which have their own search
field, it only shows once ⌘K or / opens it);
`in:` or "quotes" go straight inside the books; when nothing matches by
name it searches inside the books by itself; a book's page has its own
search inside that book (`BookTextSearch.tsx`, `?find=` opens it).
Enter acts only on rows that belong to the text in the field: pressed
while results are still on the way, it waits for them and takes the best
(or the one picked with the arrows); closing the panel in any way drops it.
Inside the books comes 30 at a time, the last row loads the next ones. "N more" on authors, series and shelves
asks for 50 more at a time, up to the API's 100 per kind, then says how many
there are; "All N books in the library" opens `/library?q=`, whose search
(`BookListQuery.Q`) also takes every book `books_fts` finds for each
word, so it never loses one of the panel's books. A smart shelf's `q` is that
same search: its count, books, covers and Kobo collection are what the
library shows for the text, ISBN and tags included.

## KEPUB and Kobo sync (feat/kobo)

**KEPUBs.** `internal/kepub` converts with kepubify (a pinned Go module,
`github.com/pgaskin/kepubify/v4`; bump it to take upstream fixes) and writes
the library's metadata into the KEPUB's package document (`PatchOPF`). The
`kepub.Service` watches `library` events: a new or changed book whose KEPUB
is missing or stale (other EPUB, other metadata, other `ConverterVersion`)
gets a `kepubify` job. No other feature has to call it: change a book,
publish the usual `library` event, and its KEPUB follows. The KEPUB is the
`book_files` row with format `kepub` (`books/<uuid>/<name>.kepub.epub`);
`kepub_status` records how it was made or why it failed (then the Kobo gets
the EPUB).

**Contents lists.** Many EPUBs list only some of their chapters (calibre
stops at 50 lines, or lists just the part pages). `epub.FullContents` spots
such a list and makes a whole, nested one from the book's own contents page
or its chapter headings: at least three numbered chapters or a tenth of all
must be missing, or one from a list of exactly 50. Headings that the list
shows to be no chapters do not count: an excerpt from another book (its
numbers fill no gap), scenes that begin anew in each listed chapter, sections
a heading level below the listed ones, parts whose chapters are all there.
Nor do pages that are not part of the story: copyright, credits,
acknowledgments, a reading guide. `kepub.FillContents`
writes it into the KEPUB (nav and NCX; the EPUB stays as it came), so the
Kobo and the web reader show the same. The pages of the book stay byte for
byte, as places and highlights name a spot in them; a nav document that is
one of the pages gets a copy with the new list. The written list is read back
before the file is used. A book whose headings say nothing keeps its list,
and so does a complete one, flat or not.
Added chapters go between the lines the book has; those keep their words,
links and nesting. Left out are scene numbers, sections, page heads of a scan
and picture names after the end. A chapter whose name is only in a picture
gets it from the `aria-label` of its section.
A number and its title on two pages are one chapter. An NCX that the book
declares as a page gets its proper type before kepubify sees it, which would
wrap it in a page and lose the list.

A new file makes the Kobo download the book again, and two KEPUBs of one book
are never the same file. So a conversion that gives the same contents leaves
the KEPUB in use, and `Service.upgrade` spares the books that need nothing
when only the contents lists of a new `ConverterVersion` differ (`+bsN`).

A `StorageError` (no space, a folder gone) or an `epub.ReadError` is not the
book's fault: the job fails, the KEPUB in use stays, and the next check tries
again. The same goes for an EPUB that is no longer the file that was imported
(its SHA-256): its KEPUB can be the last good copy. A file that can't be read
does not hold up the other books. Read a
book's zip with `epub.OpenZip`, which tells such a failure from a broken book.

**Kobo protocol.** `internal/kobo` serves a Kobo at `/kobo-sync/<token>/`
(the device's `api_endpoint`; one token and sync state per device, tables
`kobo_*`). It answers initialization, library sync, downloads, covers,
reading state, removal on the device and collections (manual shelves, one
way), and proxies everything else to `https://storeapi.kobo.com` when the
store proxy setting is on (default). Behaviour follows Calibre-Web and
Komga; no code is copied.

**Sync receipts** (`receipts.go`; owner, 2026-12-19). A sync answer can get
lost (Wi-Fi drops, the Kobo falls asleep), so nothing counts as on the Kobo
because it was sent. The sync token (`BS1.` + JSON) carries the Kobo store's
own token and a receipt, a number per answer (`kobo_devices.sync_issued`).
What an answer holds waits in `kobo_sync_pending` under that receipt; the
Kobo keeps the token of the last answer it got, so its next sync settles it:

- **Confirm:** everything up to the token's receipt moves to what the Kobo has
  (`kobo_device_books`, `kobo_device_tags`); the rest was lost and is dropped.
  The answer is then worked out against what the Kobo has, so a lost one is
  sent again. A few entries may arrive twice; a Kobo takes that.
- **Adopt:** a `BS1.` token without a receipt is from before receipts: what was
  recorded as sent then counts, nothing is sent again.
- **Fresh start:** no BookServer token (a new, reset or signed-out Kobo, or one
  that comes from the store; logged as KOB-111), or a receipt that cannot be
  right (older than the last confirmed one, or never given out: a restored
  backup; KOB-233). Every book and collection is sent again, except books
  removed on that Kobo.

What the Kobo says outside a sync wins over what is on the way: a book removed
there stays off it, and its own reading status stays. Settings > Kobo counts
books on the way and marks them (`KoboSentBook.waiting`).

**Large covers** (`covers.go`; owner, 2026-12-19 and 24). A Kobo keeps cover
files under the cover's id (`CoverImageId`) and has only those when offline.
It fetches them for a new book, with a book's download, and on a
`ChangedEntitlement` for a book whose id has no files yet. A new id in
`ChangedProductMetadata` alone is not enough: the cover then shows online
only. So the id is `<uuid>-<cover version>` and stays while the picture does,
whatever else changes (`kobo_device_covers.image_id`: what the Kobo has;
older books have the bare uuid). After a changed cover the answer says "more
to come", and the next round of the same sync asks for the picture with a
`ChangedEntitlement` under that id. The table notes which large covers each
Kobo fetched; a missing one is asked for again after waits from 5 minutes to
3 days. Books sent before this existed count as fetched. A Kobo does not keep
a picture over 2 MiB and hangs on it for minutes, so covers go out no larger
than it asks for (`covers.Fit`). The setting
`kobo.coverTrial` (book uuids, comma separated) limits these requests to some
books; not set means all.

**Changed books** (`sync.go`; 2026-12-22). A Kobo takes a known book's title,
authors, series, description and cover id only from `ChangedProductMetadata`.
`ChangedEntitlement` tells it to look at the file (and the cover, above)
again and leaves the details as they were. So changed details go out as the
first alone, a changed file as both. `kobo_device_books.version` covers
details and file together, `file_sha256` the file. The Kobo shows new details
once its book list is left (open and close any book).

Reading state rules: a Kobo's report updates `reading_states` (and
`kobo_reading` keeps its exact position), then calls
`kobo.Service.ReadingChanged` (wired to the Hardcover push). "Finished" makes
a book Read only when that Kobo's own status changes to it (compared with
what it last reported or was sent: `kobo_device_books.kobo_status`, or a
status on the way). A
repeated or merely stored "Finished" leaves the library's status alone, so a
reread or DNF set in the library or on Hardcover stays (owner, 2026-12-19);
the position is still saved. Another reading
of a book (the Kobo's status goes from Finished or unread to Reading, or
`TimesStartedReading` goes up while Reading) starts without the last one's
position, percentages and time left; only what that report itself brings
counts. A Finished the Kobo was sent, because the book was read elsewhere,
counts like its own once it arrived. If the Kobo reports Reading before a sync
confirmed that, the next sync settles it: with a confirmed Finished the Kobo
opened the book again (the row in `kobo_sync_pending` is kept as Reading), a
lost one is sent again. Whether opening a book makes it Reading here is the
next section. A report that only brings reading time publishes the `library` event,
so pages refresh, but does not call `ReadingChanged`. The server
sends reading state to a Kobo when it first sends a book (a new Kobo
starts where the last one was), and afterwards "Finished" for books
that became read elsewhere and the place of books read on in the web reader
(below). The web page is `/kobo`; the management API is
`/api/kobo*`.

**Places** (`kobo/places.go`, `kobo/web.go`; owner, 2026-12-22). The web reader
is one more source of reading beside the Kobos, with the key -1, and
`applyReadingTx` is the one set of rules for all of them: looks, minutes,
rereads, finishing, the push to Hardcover.

- `reading_places` has every source's last place: a page file, a sentence
  (`kobo.29.5`) and whole percent, cut off as the Kobo does. The newest one is
  the book's; `kobo_reading` holds it, `source_key` says whose it is.
- A source that names the place it named before has not moved. Its minutes and
  status count, but a newer place of another source stays: a Kobo reports a
  book also when it is closed with no page turned.
- A late report (from a Kobo that was offline, a phone without signal) counts
  its minutes on their day, and a Finished makes the book Read. Its place loses
  to a newer one. A losing place that is more than two pages further ahead is
  `offered`: the web reader asks once which to keep.
- `lookup` reports of the web reader (a jump from search or contents) count
  minutes and move no place before `kobo.readingMinutes` in that passage.
- The web's minutes are `kobo_reading.web_minutes`, summed from
  `web_reading_sessions`. `spent_minutes` stays the Kobo's own total, which is
  what it gets back.
- A look in the web reader into a book that is not being read stays in
  `reading_places`: no Kobo hears of it. It becomes the book's place when the
  book turns into one being read that day.
- A Kobo asks "go to the newer place?" when a book is opened and
  `GET .../state` has a later time and another place. So the answer is made to
  look newer than what that Kobo last said, until a page is turned on it. A sync
  brings the web's place as `ChangedReadingState` (receipt op `place`). A place
  that has no sentence to name is not sent: the Kobo would open the book at its
  start.

**Looks** (`kobo/looks.go`, `store/looks.go`; owner, 2026-12-22). A Kobo calls
a book Reading as soon as it is opened, and so does the web reader. In the library that is only a look
until enough minutes came together on one local day:

- **Want to read:** `kobo.readingMinutes` (5) in a day make it Reading. It was
  started when that day's reading began, not at the first look.
- **Read, DNF:** the book keeps its status, dates and rating.
  `kobo.rereadMinutes` (30) in a day add the review item `reading.reread`.
  `reread` starts a new reading on the first such day (and finishes it at once
  if the Kobo got to the end meanwhile); `justLooking` forgets the looks.
- Looks on different days do not add up. Finished on the Kobo makes a book
  Read however short the look was. A status set by hand or on Hardcover needs
  no minutes.

Until then a look goes nowhere: no Hardcover, no event, no stats. What it
brought is held in `kobo_looks`; `kobo_reading.look_minutes` keeps it out of the
Kobo's running total. Every change of status settles the looks
(`store.SettleLooksTx`): to Reading, or Read by finishing on the Kobo, those
since the day the reading began move to `reading_log` and count after the
fact; all others are dropped.

Pages follow from the position, and people leaf through a book they look into.
A day whose distance is more than two pages a minute counts as a jump: its
pages are estimated from the minutes (1.2 a page) from where the day began, and
marked `reading_log.estimated`.

A Kobo first reports a new book after some minutes in it. That first total
counts when it fits into the day; a longer one is from before, on unknown days,
and makes the book Reading without counting anywhere. For a first evening that
runs past midnight, the time since the book was sent to the Kobo counts as well,
24 hours at most. All of it belongs to the day of the report.

The Kobo itself still lists the book as being read. `kobo_device_books.opened_at`
says when it was opened there: if that was after the library's status changed,
no Finished is sent to it and it keeps its place.

## Highlights (feat/highlights)

Highlights, notes and bookmarks come from the Kobo, highlights and notes also
from the web reader. Those go to the Kobo only when that is turned on (below);
nothing made on a Kobo is ever changed or deleted there from here. Start-up
points the Kobo's `reading_services_host` at the sync address, so the Kobo
sends its annotation calls (`/api/v3/content/checkforchanges`,
`/api/v3/content/<book>/annotations` GET/PATCH) to the server; a Kobo that
drops the path calls them at the server root (`kobo.RootHandler`, device
found by `x-kobo-deviceid`).

- Store proxy on and a signed-in Kobo: every call goes on to Kobo's own
  reading services unchanged and the server keeps a copy (uploads and full
  downloads), plus a one-time copy of existing highlights per book. Kobo's
  cloud stays what the Kobo syncs against. A full download trashes only
  highlights a Kobo synced before that are missing from it. Imported ones
  stay until a Kobo or its cloud has sent them once (an unchanged copy
  counts), ones deleted on the Kobo and restored here stay until they are sent
  again (`annotations.restored`), and an empty download trashes nothing (a
  reset Kobo, or a book the cloud does not know). A deletion on the Kobo
  arrives by the highlight's id.
  A list that overlaps with an upload of the same book
  (`kobo/annotation_uploads.go`) is only merged, and the book is copied again
  at a later sync. A change the cloud refused or did not answer stays on
  record (`annotation_pending`, `highlights/pending.go`) until an upload of it
  succeeds or a complete list shows it; until then no list trashes, brings
  back or overwrites that highlight.
- Otherwise: uploads are kept, `checkforchanges` says "nothing changed" and
  downloads answer 401. A Kobo takes a download as the complete set for the
  book and deletes what is missing, so it is never sent one.
- `internal/highlights` owns the `annotations` table (the Kobo's JSON kept
  whole), page numbers (printed page from the EPUB page list, else an
  estimate from the page count; `locate.go`), the 30-day trash, the
  KoboReader.sqlite import and Hardcover quotes (reading journal, off by
  default; `hardcover/quotes.go`).
- One highlight by hand (feat/highlight-send): `POST` and `DELETE
  /api/highlights/{id}/hardcover`, whatever the setting. `hc_choice` keeps
  the decision (`send`: the setting's loop never removes it; `skip`: never
  sends it), `hc_journal_id` and `hc_sent_at` what is on Hardcover. No
  duplicates: one sender per highlight at a time, an existing entry with the
  same text is taken over, and adding is not repeated after a lost answer.
  A quote deleted on Hardcover is noticed when it would be changed (asked
  first: Hardcover answers a change to a deleted entry as if it had worked).
  It is added again only if the highlight's text or note changed here; for a
  new page number or privacy setting it is marked as not on Hardcover
  (`hc_hash` = `gone:...`) until the text changes or it is sent by hand.
- Web highlights to the Kobo (`kobo/web_highlights.go`, setting
  `kobo.webHighlights`: off by default, one book, or all): the server puts
  them into Kobo's cloud and the Kobo fetches them from there. It is never
  handed a list made here, because it deletes whatever a list lacks. They go
  when the Kobo asks about a book (`checkforchanges`), before its question is
  passed on, with the sign-in of that request, which is never kept or logged.
  Without a signed-in Kobo and the store proxy they stay here.
  - `annotation_cloud` (`highlights/tokobo.go`) has what the cloud has of
    each; whatever differs from the highlight itself is still to be sent, so
    changed notes, deletions and restores follow. Contents are compared, never
    times: the cloud puts its own time on what it takes.
  - The cloud's list is fetched before (nothing is sent without it; it shows
    what an earlier try got through although its answer was lost) and after.
    Should it then lack a highlight it had before, that one is put back and
    the setting turns itself off, with the reason on the Kobo page.
  - A Kobo waits at most 10 seconds for it; the rest goes with the next sync.
    A change the cloud turns down five times waits for a new change of the
    highlight or of the setting. A highlight whose words are not in the
    book's KEPUB is not sent.
  - Coming back from the Kobo it is the same highlight, by its id, and stays
    one from the web reader. Changed on both sides between two syncs, the
    note written here wins.
- API: `/api/highlights*`; live updates: the `highlights` event.


Each chunk is a branch in its own worktree inside the BookServer folder:

```sh
cd /path/to/BookServer/repo
git worktree add ../worktrees/import -b feat/import
```

Hot spots and how to avoid conflicts:

| File                                   | Rule |
|----------------------------------------|------|
| `api/openapi.yaml`                     | add your paths and schemas in their own block; don't reorder others |
| generated files (`gen.go`, `dbq/*`, `schema.d.ts`) | never merge by hand: take either side, then run `scripts/gen.sh` |
| `cmd/bookserver/main.go`               | one `Register` / wiring line per feature |
| migrations                             | new timestamped file per change |
| `web/src/router.tsx`                   | one route entry per page |

## Web reader (feat/reader-p0 to p9)

`/read/:bookId` is a window of its own, outside the app's shell, loaded only
when one opens. It reads the **KEPUB**, so a place is the same sentence on
the web and on a Kobo (rules under Places, above).

- Server (`internal/reader`, `/api/reader/{bookId}`): the chapters and the
  contents, the files of the book straight out of the zip (still compressed,
  cached for good under the file's sha, with a CSP that allows no script; the
  last 4 books stay open for 10 minutes), the place, highlights, and the
  range of a search hit. The page reports facts (sentence, seconds); what
  they count for is decided here.
- Web (`web/src/reader`): `engine/` lays each chapter out in a frame with CSS
  columns and keeps the previous and next one ready. It is plain TypeScript
  behind `types.ts`; the window, bars, panels and highlights are React around
  it.
- A `library` event with `reading: true` means only the reading state
  changed. The window sends a report every few seconds, so it does not load
  the book and its highlights again for those.
- Reports go out in order per book. One the server fails on holds back only
  its own book's; without any answer all of them wait.
- Without a connection: the engine keeps the book's text (up to 10 MB), so
  reading goes on across chapters. Reports and new highlights wait in
  `localStorage` and go out when the connection is back, the reports of a
  closed window when the next one opens, before it asks for the place.
  Reloading or opening a window needs the server.
- Plain http (the home network): no `crypto.randomUUID` or `crypto.subtle`,
  no service worker.

## Commands

```sh
source /path/to/BookServer/env.sh   # always first on the Mac
scripts/gen.sh       # regenerate from api/openapi.yaml and SQL
scripts/dev.sh       # server on :8200 + Vite on :5173 with hot reload
scripts/build.sh     # dist/bookserver-linux-arm64 with the UI embedded
scripts/deploy.sh    # build, copy to bookhost, restart the service
scripts/test.sh go ./internal/<pkg>/...   # tests of what you touched (see testing.md)
# sample library for UI work (prototype books + 3000 generated ones), in an empty data folder:
cd server && go run ./cmd/devseed -data $BS_ROOT/tmp/devdata -covers $BS_ROOT/prototypes/r3-fable/covers -extra 3000
```

## Running another UI

- Serve a different folder from the same server: `-ui-dir /path/to/ui`.
- A second server for tests: `-test-server` (or `BOOKSERVER_TEST_SERVER=1`)
  gives it orange icons and the name "BookServer Test". Set it where that server is
  started, not in its data, so that a copy of the data can never carry it along.
- Or host it anywhere and allow its origin: `-cors https://other-ui.example`
  (or `BOOKSERVER_CORS`). The spec is served at `/api/openapi.json`.

## Activity and settings (feat/tidy-nav)

`GET /jobs/tasks` lists every kind of background work once: the jobs
package groups the kept runs by kind (or by a kind's `Variant`, e.g. the
quick and full Hardcover refresh) and adds last run, last success, runs and
failures of the last 7 days and, for scheduled tasks, the next run. A
feature names its tasks with `jm.DescribeTask(kind, variant, jobs.TaskInfo{Title,
Description, Every, Next})`; `Next` returns the next run or why it is paused.
The Jobs page shows these rows; every single run stays in the activity log
(`/settings/activity?job=<id>`).

**Failed changes in the web UI.** `createQueryClient` (`web/src/api/queryClient.ts`)
has one `MutationCache` that reports every failed mutation to `<Failures/>`, a
message below the top bar with Try again where that can help (no answer or a
5xx). Every `useMutation` names itself with `meta.failed`; a test checks that.
A component that shows the error itself passes `meta.inline`, usually
`useShownHere()`, which hands over to the app-wide message once the component
is gone. Anything else that fails without a place on screen can call
`useFailures.getState().report(...)`.

Settings live under `/settings/*` (`web/src/settings/SettingsLayout.tsx`):
Kobo (`/settings/kobo`, with `GET /kobo/activity`: books recently sent and the
latest Kobo log lines), Hardcover sync (`/settings/hardcover`), Jobs (`/settings/jobs`) and Activity
(`/settings/activity`: the log, plus Hardcover duplicates to merge). The top bar
is Home, Library, Highlights, Review, Settings. Old addresses (`/kobo`,
`/sync`, `/jobs`, `/activity`, `/log`, `/settings/log`) redirect, keeping `?query` and
`#anchor` (`MoveTo`).
