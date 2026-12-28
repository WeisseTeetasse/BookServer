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
  runs a full sync now. A refresh that failed is tried again after the
  regular 30 minutes, not earlier. Only a 401 (or GraphQL saying the token is
  bad) counts as a rejected token and stops the sync; a 403 refuses one
  request (missing scope, a proxy in between) and is a failure like any other.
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
- **Events:** `hardcover` with `what` = status | lists | userBooks | matches | upNext,
  plus `library` `updated` when a match links a book.

## Decisions (owner, 2026-12-15)

- Confident matches are linked automatically; only uncertain ones go to the
  review queue.
- Linked books show Hardcover's details (see "Metadata from Hardcover"
  below, Phase 2 review chunk).
- Sync every 30 minutes (quick), full every 6 hours.

## Review queue

Uncertain matches (`review`) and books with no plausible match (`none`)
wait in the shared review queue as kind `hardcover.match` (reason
`uncertain` or `notFound`). `matchOne` adds or removes the item in the same
transaction as the `hc_matches` row, and `SetMatch` removes it, so the queue
and the matches never disagree. Actions: `link` with `choice` = the
Hardcover book id, or `noMatch`. Both go through `SetMatch` (state
`confirmed` / `rejected`, which later runs keep). The web review screen is
`/review` (`web/src/review/`).

**Records that are gone** (`gone.go`, kind `hardcover.gone`, owner,
2026-12-22). Hardcover merges duplicates: the old record stays, but its
editions and shelf entries move to the one its `canonical_id` names. A deleted
record is only missing from the answers. Every full refresh asks for the ids of
all linked records (`BookServerLinks`, one request per 100).

- `merged`: the record has a `canonical_id`; that book is the suggestion.
- `deleted`: missing for at least an hour, in every answer since (`missing_since`,
  then `gone`). A failed answer, or one with none of the books in it, counts for nothing.
- The library book keeps everything it shows (its record's details are not
  fetched or cleared any more) and is left out of the two-way sync, already
  while its record is only missing. When the record is back, the question goes
  away and the book is compared again.
- `link` goes through `SetMatch`, for all editions linked to the old record;
  `keep` is remembered in `hc_matches.kept_hc_id`, for that record only.

## Metadata from Hardcover

`apply.go`. A linked book shows its Hardcover book's title, subtitle,
authors, series and number, description, cover, page count and year, as
`GET/PUT /api/hardcover/metadata` says per field:

| Mode      | Meaning |
|-----------|---------|
| `replace` | Hardcover's value when it has one (default for every field) |
| `fill`    | Hardcover's only when the file has none |
| `off`     | always the file's |

- The book file's own details are stored once in `book_metadata.file_values`
  before anything is changed; the file's cover is copied to
  `covers/<uuid>/file.jpg`. The EPUB itself is never changed.
- `hardcover.metadata` jobs do the work: after a match job (for confident
  matches), a few seconds after review decisions (batched), at start for
  anything missed, and for every linked book when the settings change. Each
  job first fetches the full details of the Hardcover books involved (one
  request per 100 books); search results in the cache can lack page counts.
  They can lack other details too, so only a full answer (`Book.Complete`)
  removes a subtitle, description, page count or series that is gone on
  Hardcover. The book then shows the file's value again, or none when the file
  has none. A number never moves to another series name.
- An ISBN found inside the book while matching counts as the file's own detail
  (`foundISBN`): it joins `file_values`, so it survives the next apply, and it
  is only shown when the owner did not set the ISBN by hand.
- Unlinking (`noMatch`, or `PUT /hardcover/matches/{id}` with null) puts the
  file's details and cover back and drops the `book_metadata` row.
- `PUT /api/books/{id}/metadata {source: file|hardcover}` keeps one book on
  its file's details while linked, or goes back to Hardcover's. `Book.metadataSource`
  says which is shown; the book page offers the switch.
- Hardcover's cover replaces the file's unless it is clearly smaller (under
  3/4 of the height). Covers come from Hardcover's CDN, not the API, so they
  do not count against the rate limit.
- A change on Hardcover reaches the linked books with a full refresh (every
  6 h): `refreshAppliedDetails` compares what each book shows with what
  applying the cached details would show now, own edits included, and queues an
  apply for the ones that differ. Hardcover's details of a book are fetched
  again only every 30 days, so a change can take that long.
- `book_metadata.auto_cover_url` is the main picture the automatic cover was
  decided with, shown or turned down. When Hardcover has another one, or none
  is on record (the download failed, or it was decided before this was kept),
  the refresh above has it fetched. Covers chosen by hand stay, and the same
  picture at a new address changes nothing.
- A year from Hardcover does not replace a fuller date of the same year from
  the file.

## Details edited by hand, chosen covers (owner, 2026-12-22)

`edits.go`, table `book_edits`. A book's details come in three layers: the
file's, Hardcover's on top (the table above), and what the owner set by hand
on top of both.

- An edit always wins: over a sync, a new match, unlinking, the settings
  above and the file/Hardcover switch of one book. After an edition swap the
  surviving book keeps its edits.
- `GET /api/books/{id}/details` gives the values shown, the `automatic` ones
  (without edits) and the list of `edited` fields. `PATCH` takes only what
  changed in `set`, and in `reset` the fields that go back to the automatic
  value. A value equal to the automatic one is not kept as an edit; an empty
  one is (the book then has none), except for the title.
- Nothing edited here is sent to Hardcover.
- `GET /api/books/{id}/covers` lists the file's cover and those of all
  editions on Hardcover (one request; up to 100). `PUT` with `automatic`,
  `file` or `hardcover` and `imageUrl` starts a `hardcover.cover` job that
  fetches the picture; only addresses on Hardcover's own hosts are taken. A
  chosen cover is an edit like the others, so the size rule above does not
  apply to it.

## Change match (owner, 2026-12-26)

A linked book can be linked to another Hardcover book from its book page
("Change match", same candidates and search as the review screen; a pasted
hardcover.app book link finds that book). `PUT /hardcover/matches/{bookId}`
does it (`Service.ChangeMatch`, changematch.go):

- Reading values the sync took over from the old book and not changed here
  since go back to their value from before: per field, the newest finished
  lines of `hc_sync_log`, while they are pulls from the old book, lead back
  to the value before them (history line with direction `none`). The log
  keeps 5000 lines; an older pull stays.
- The agreement with the old book does not count for the new one, so the
  first comparison runs as for a newly linked book (the library's own values
  go to the new book, an empty or want-to-read side takes the other's).
- Open conflicts go. A place on Up next moves to the new book.
- `removeOld` takes the old book off the Hardcover shelves and its Up next
  lists through `hc_removals`, unless another library book is linked to it.
  Removing a shelf entry now always takes it off Up next too: Hardcover
  keeps list entries of a deleted shelf entry (checked live 2026-12-26).
- Details and covers edited by hand stay; quotes sent to the old book stay
  there.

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

## Two-way sync (feat/hc-sync)

Code: `server/internal/hardcover/sync.go` (engine), `syncsettings.go`
(rules), migration `20261215181000_hc_sync.sql`. API: `/hardcover/sync*`.
Web: `/settings/hardcover` (`web/src/settings/HardcoverSyncPage.tsx`).

**Comparison.** Per linked book (`books.hardcover_id`) and field (status,
progress, rating, started, finished) three values are compared: the
library's (`reading_states`), Hardcover's (`hc_user_books`, the cache) and
the value both last agreed on (`hc_sync_base`). The side that differs from
the agreed value changed; if both did, the conflict rule decides
(`hc_sync_conflicts` and a `hardcover.conflict` review item for "ask").
Values are compared in library terms: status names, progress in whole
percent, dates as YYYY-MM-DD. Every new percent goes out (owner,
2026-12-20); Hardcover keeps pages, so in a short book, where a percent can
be the same page, the page decides (`agrees`). "Unread" and "want to read" are one status. Hardcover "paused"
counts as reading, "ignored" as not on a shelf.

**Taken off Hardcover.** A compared book that is no longer on any
Hardcover shelf was taken off there: the agreed status becomes "none"
(`hc_sync_base.status = ''`, `removed_at` set) and the library keeps all
its values. It is not added again, unless its status changes in the
library after `removed_at`: the newer change wins and it goes back as on
its first comparison, with all its values (owner, 2026-12-17). Other
changes (progress, rating) leave it off. The same goes for a status changed
here before the removal was noticed, when the library wins.

**Conflicts under "Ask me".** An open conflict always holds the current
values: every comparison brings it up to date. A UI sends the values it
showed with the decision (`seen` in `POST /review/{id}/resolve`); if they are
not the current ones any more, the answer is 409, nothing is settled and the
conflict is fetched again. "Keep library" for a book that was taken off
Hardcover drops the agreement (the `hc_sync_base` row) instead of agreeing
on "none", so the next comparison adds the book like a first one, and tries
again if that fails. "Keep Hardcover" leaves it off.

**Taking values over.** A status from Hardcover follows the library's own
rules for it (`applyPulls`): read sets 100 %, want clears progress and
dates. Reading after read (a reread started on Hardcover) starts over as a
reread started here does: progress is cleared, the finish date goes, and
the start is the new read's on Hardcover, or none, never the old read's or
a made-up one. Hardcover's progress for the new read may then be taken over
once (see below).

**Read again before Hardcover heard of it.** A reread finished on the Kobo
before the question was answered reaches Hardcover as Read with later dates. If
it began after the finish date there, `applyPushes` adds a second read; the
first one keeps its dates.

**Noticing changes.** Triggers on `reading_states` record when each field
changed (`reading_changes`, for "newest wins") and queue the book in
`hc_sync_queue`, so every writer (API, Kobo sync, ...) is covered without
calling anything. Linking a book queues it too. Hardcover changes arrive
with the refresh (quick every 30 min): it compares the books whose entry
changed, every linked book on the 6-hourly full refresh.

**Pushing.** The sync loop drains the queue: `instant` about 15 s after a
change (edits in between are combined), `batched` every N minutes,
`manual` only on `POST /hardcover/sync/run`. The comparison after a refresh
takes values over in every mode but pushes only in `instant` mode; in the
other two the edits stay queued for the next batch or "Sync now". Failed pushes stay queued with
backoff (1 min, 5 min, 30 min, 2 h, then 6 h); a rejected token or the
daily limit stops the round. Writers that want an immediate push (Kobo)
call `Service.PushReading(ctx, bookIDs)`.

**Up next.** A book being read is taken off the user's own Hardcover lists
called "Up next" (`upnext.go`; owner, 2026-12-19), wherever the reading
began, also for books not in the library. Only the exact name counts, with
case and spaces ignored ("Up Next", "UpNext"); "Up next archive" and lists
you follow are never touched. (The home widget's automatic choice of a list
to show is looser, but only shows.) It follows the status rule: nothing is
taken off while statuses do not go to Hardcover (From Hardcover, Off) or the
sync is off. It happens at the end of a queue round, after the status itself
went out, and is not undone when the status changes again. The preview lists
it and the history shows it, as field `list`; a book still waiting in the
queue, or whose status is about to be taken over, is previewed with that
condition. Both use the same planner (`upNextLeavers`). 2 requests per book.

**Up next by hand** (`upnextadd.go`; owner, 2026-12-26). The book page has an
Up next button (`GET`/`PUT`/`DELETE /books/{id}/up-next`). A press is stored in
`hc_up_next_queue` and sent by the sync loop right away, whatever the sync
rules and the push timing, like a highlight sent by hand. A book that is not
linked yet waits there until it is; what Hardcover refuses is tried again with
the usual backoff. The book goes at the end of the first own list called "Up
next" and, taken off, leaves all of them. A book being read cannot be put on,
and one started while it waits is not sent. Without such a list the server
answers 409; it does not make one. `insert_list_book` without a position adds
at the end, and for a book already on the list returns the existing entry
(checked live 2026-12-26). A refresh that asked for the lists before a change
made here does not undo it in the cache (`listWritten`). 1 request to add, 2
to take off.

**Cost.** Adding a book as want-to-read: 2 requests (look up, add). A status or rating
change: 2 (update, refetch). Progress or dates: 2 to 4. Comparing costs
nothing (cache only). The preview (`POST /hardcover/sync/preview`) shows
what a sync would do under any rules without changing anything. It also
lists a waiting review and progress about to be taken over once (below),
found with the same queries the sync uses.

**Log.** `hc_sync_log` keeps the last 5000 actions (done, failed, skipped,
conflict); skips are logged once per value.

**Rules (settings, `hardcover.sync`)** and their defaults:

| Rule | Default |
|---|---|
| enabled | off until owner confirms the rules |
| status | both ways (owner, 2026-12-15) |
| progress | to Hardcover only: progress comes from the Kobo (owner, 2026-12-15) |
| rating | both ways |
| dates | both ways |
| lists | off (needs shelves) |
| statusFromHardcover | all |
| conflicts | newest change wins |
| push | instant |
| addToHardcover | on: linked books go to Hardcover as want-to-read |
| hardcoverOnly / libraryOnly | list |

**Progress taken over once (owner, 2026-12-18).** One exception to "progress
comes from the Kobo": a book that is being read here with no progress, that
no Kobo has reported progress for, and that Hardcover has as reading or
paused with some progress, takes Hardcover's progress once (`seed.go`, run
at the start of every comparison and after status pulls; it uses the cached
shelf, no requests). It is stored as `reading_states.progress_seed`, and
`progress_seeded_at` makes sure it happens only once per book. It adds no
"read today" step to the reading stats. A Kobo's first sync of the book
sends it as `ProgressPercent` with the exact place for it, worked out from the
KEPUB (`withPlace` in `kobo/sync.go`, `epub.KoboPlace`): a Kobo only shows the
percentage, and opens a book without a place at its start. Kobo reports lower than the
seed do not change the library until the Kobo passes it, and until then
every Kobo is sent the library's percentage, not that lower position or the
time left from it; a report with a position but no `ProgressPercent` counts as
lower. Now reading and the book page ignore the Kobo's time left meanwhile. A
status change also ends that guard. After that, progress comes only from the
Kobo again.

With the progress rule off nothing is taken over, and the preview does not
list it (owner, 2026-12-19). Such a book stays eligible, so turning progress
on again takes it over then.

**Hardcover write behaviour (checked live 2026-12-15).** Status 2
(reading) opens a read started today; status 3 (read) finishes the open
read today with progress 100 %. A rating sent without a status marks the
book read, so the sync always sends the status along. A read's progress
is computed from `progress_pages` and the edition's pages; `progress`
itself is ignored. `progress_pages` is dropped without an error when the
edition has no pages; an audiobook edition with a length takes
`progress_seconds`. A read's `edition_id` also changes the edition of the
shelf entry; changing it back keeps the read's progress (both checked
2026-12-20). So progress goes out as pages, else as seconds, else as pages
of the most used edition that has some, giving the shelf its own edition
back right after (2 to 3 more requests); with no such edition it is noted as
skipped (`readProgress`). Changing a read bumps `user_books.updated_at`. Partial
read updates keep the other fields. `rating: null` clears a rating.
`insert_user_book` for a book already on a shelf returns that entry's id
and overwrites its status, so the sync looks the book up first when its
cache has no entry (2 requests for a new book).

| Mutation | Arguments | Returns |
|---|---|---|
| `insert_user_book` | `object: UserBookCreateInput!` (`book_id`, `status_id`, `rating`, `edition_id`, `date_added`, …) | `{ id error user_book }` |
| `update_user_book` | `id: Int!, object: UserBookUpdateInput!` | `{ id error user_book }` |
| `delete_user_book` | `id: Int!` | `{ id }` |
| `insert_user_book_read` | `user_book_id: Int!, user_book_read: DatesReadInput!` (`started_at`, `finished_at` as dates, `progress_pages`, `edition_id`) | `{ id error }` |
| `update_user_book_read` | `id: Int!, object: DatesReadInput!` | `{ id error }` |
| `insert_list` / `insert_list_book` / `delete_list_book` | `object: ListInput!` / `{list_id, book_id, position}` / `id` | `{ id }` |

## Reviews written here

Stars go to Hardcover as any rating does. The text is kept in `own_reviews`
and sent by the same sync (`ownreview.go`): same queue, retries and backoff,
after status and rating, following the rating's direction rule. A book
without a Hardcover record keeps its review until it is linked.

- **Never overwritten unseen.** `own_reviews.hc_text` is the Hardcover review
  the form showed, `hc_spoilers` its spoiler mark. Right before sending, the
  entry is fetched; if its review is another one, or only its mark changed
  and ours says otherwise, nothing is sent (`state = conflict`) and the `reading.rate`
  item comes back with reason `hardcoverChanged`, showing both. Skipping it
  keeps Hardcover's. Hardcover's plain copy of our own review (a retry after
  a lost answer) is recognised as ours, not as a change (`sameReview`
  ignores Markdown marks, `sameWords` all but letters and digits).
- **Sent only once Hardcover shows it.** After writing, the entry is fetched
  again (see Late answers) until it shows our text, perhaps as plain text,
  with our spoiler mark. While it still shows the old review, ours stays
  `pending` and visible, and the next try (usual backoff) checks again
  before sending anything. A third review showing up right after ours went
  out is handled like a change before sending: conflict, and the owner is
  asked.
- After sending, Hardcover's version is the one shown.
- **Drafts in the browser** keep the Hardcover review (and spoiler mark)
  they were written against. If it changed by the time the draft is
  reopened, the form shows the one there now beside the draft ("Use this
  one" takes it over) and saving sends it as `hardcoverText`
  and `hardcoverSpoilers`.
- The sync history says how long a review was, not what it says.

Checked live 2026-12-19 (`update_user_book`): `review_markdown` sets the
review, read as Markdown, with line breaks kept; `review_raw` gives it back
as plain text (`*` and `#` marks gone). `review_has_spoilers` and
`reviewed_at` (a date) are stored with it. An empty or null `review_markdown`
is ignored without an error; a review is cleared only by a `review_slate`
holding one empty paragraph. A later rating keeps the review.
A review sent alone leaves the status as it is (checked live 2026-12-19,
`TestLiveReviewKeepsStatus`), so a review goes out with the review fields
only; the status and rating stay with the field sync and its rules (BS-21).
A rating needs the status along (alone it marks the book read). When the
status itself is not being sent, the sync fetches the entry first (one extra
request); a status changed there, with an `updated_at` newer than the cached
one, is saved and the book is compared again under the sync rules.
`insert_user_book_read` is sent once (`DoOnce`): after a lost answer the
next try fetches the entry and changes the read Hardcover may have added
(BS-22).

**Late answers.** For a moment after a change Hardcover can still answer with
the old entry (seen live: a new review missing, and the read that status 3
opens missing). `settledUserBook` looks again for up to 7 seconds, so a
review is not taken for lost (nor an old one for ours) and no second read
is added. When a book is started again, the old answer shows the read that was
finished before; its dates and pages are never written over (`earlierRead`):
the sync waits for the new read, and adds one if the status arrived without
it. While the entry still has its old status after those 7 seconds, nothing
about the read is sent, and the sync tries again later. The values just
sent go into the cache whatever it answers (`keepPushed`): an old answer
would look like a change made on Hardcover and undo the library's.
For the same reason a refresh does not save its answer over an entry cached
after it asked Hardcover (a push finished meanwhile), unless Hardcover's
`updated_at` in the answer is newer than the cached one (edited there after
the push). Those entries are not deleted by a full refresh either.

## Duplicate records and editions (feat/hc-duplicates)

Matching links a library book to a Hardcover **book**, never to an
edition, and the sync never changes editions on Hardcover (the owner often
owns both the print and the ebook edition). A different ISBN of the same
book therefore lands on the same shelf entry.

The one case that goes wrong is Hardcover having the same book twice as two
book records: the library book is linked to record A while the owner's
shelf has record B. Code: `server/internal/hardcover/duplicates.go`.

- **Detection.** A linked book with no shelf entry whose title (similarity
  >= 0.95) and author (>= 0.85) match a book on the shelves (any status but
  ignored) under another id. Computed when needed, nothing is stored.
- **Sync.** Such a book gets no second shelf entry: every field is logged as
  `skipped` with the reason "possible duplicate on Hardcover".
- **Settings > Activity** lists them (`GET /hardcover/duplicates`) with links
  to both records. The owner is a Hardcover librarian and merges the records
  there; "Check again" (`POST /hardcover/duplicates/{bookId}/check`, job
  `hardcover.recheck`) fetches the shelves, matches the book anew and says
  whether it is still a duplicate. After the merge the book links to the
  shelved record, gets its details and syncs with that entry.

## Reading journal and goals (feat/widget-home)

Every refresh (quick and full) also copies, for the home widgets:

- **Goals** (`me { goals }`) into `hc_goals`, whole. Read only in BookServer:
  goals are set and changed on Hardcover (owner, 2026-12-16). API:
  `GET /hardcover/goals`, with the pace worked out.
- **The reading journal** (`reading_journals` of the user, events
  `progress_updated` and `user_book_read_finished`, only ids above the last
  one seen, setting `hardcover.journal`) into `reading_log` as
  `source = 'hardcover'`. Hardcover returns at most 100 rows per request
  whatever the limit, so only an empty page is the end. A
  `progress_updated` event knows the pages before and after the step
  (`progress_pages_was`, `progress_pages`); that difference is stored, since
  `pages_delta` is sometimes wrong. Steps over 25 % of a book that finish it
  or are over 150 pages are left out: they are books marked read or
  catch-ups, not a day's reading. A completion step entered later than the
  read's finish date is counted on the finish date.
  `reading_journals_aggregate` is not open to API tokens.

The journal gives pages per day and the streak from before BookServer (see
[widgets.md](widgets.md), "Reading history"). Switching to another Hardcover
account drops both. Books finished per year and month come from Hardcover's
finish dates, the same way its reading goal counts them.

## Testing

```sh
cd server && go test ./internal/hardcover            # mock server, no network
HARDCOVER_TOKEN=$(cat ../../.secrets/hardcover.token) go test ./internal/hardcover -run Live -v
```

The live test is read only and uses about ten requests. The token lives in
`BookServer/.secrets/hardcover.token` on the Mac (outside git). Its account
is a test account that may be changed freely.
