# Testing

BookServer has one test suite, designed once for all code. It is **not**
run on every change: run the tests of what you touched, and the whole suite
only when it is asked for. GitHub Actions runs the offline layers before it
publishes a Docker image (see [In GitHub Actions](#in-github-actions)).

## Standing rules

- **New code ships with tests for that code**, in the same commit or
  branch: a new endpoint gets its contract case, a new rule gets a test that
  states the rule.
- **Run only what you touched**: `scripts/test.sh go ./internal/<pkg>/...`,
  `scripts/test.sh web src/<area>`. The full suite (`scripts/test.sh all`)
  only on demand.
- **Don't cheat.** Expected values come from the product rules, the docs,
  `api/openapi.yaml` and the code's doc comments, never from running the code
  and pasting its output. No tautological tests, never mock the unit under
  test, no `t.Skip` / `it.skip` to hide a failure, never weaken an assertion
  to make it pass, never change production code only to make a test pass.
- **A failing test is either a test bug or a product bug.** Fix the test, or
  fix the code in its own commit together with the test that caught it. A
  bug that needs a product decision keeps its failing test on a branch (not
  on main) and goes to the owner.
- **Flaky means broken.** Fix the root cause (inject a clock, wait on the
  real condition), never add sleeps or retries.

## How to run

Always `source /path/to/BookServer/env.sh` first on the development Mac
(`scripts/lib.sh` does it for the scripts).

```sh
scripts/test.sh go [packages...]        # Go tests (default: all)
scripts/test.sh race [packages...]      # with the race detector
scripts/test.sh run <pkg> <regexp> [n]  # one test, n times (hunting flakiness)
scripts/test.sh contract                # every endpoint against api/openapi.yaml
scripts/test.sh web [files...]          # web tests (Vitest)
scripts/test.sh cover                   # coverage, Go and web (fails if a test fails)
scripts/test.sh e2e [files...]          # WebKit end-to-end against the real server (web/e2e)
scripts/test.sh offline                 # a plain run contains no live test (only lists tests)
scripts/test.sh live                    # real Hardcover API, read only (token needed)
scripts/test.sh all                     # offline + race + web (not e2e, not live)
```

Plain commands work too: `cd server && go test ./internal/kobo/`,
`cd web && npx vitest run src/search`.

### Which command runs which layer

| Command | Runs | In `all` | In GitHub Actions |
|---------|------|----------|-------------------|
| `offline` | lists the Go tests, runs none: no live test without the tag | yes | `backend` |
| `race` (or `go`) | every Go test: unit, integration, contract, protocol fakes | yes | `backend` (race) |
| `contract` | only the API contract and event-stream tests (also inside `race`) | via `race` | `contract` |
| `web` | Vitest | yes | `frontend` |
| `npm run typecheck`, `npm run typecheck:test` (in `web`) | TypeScript for the app and for the tests | **no** | `frontend` |
| `e2e` | WebKit end to end against the real server | **no** | **no** |
| `live` | the real Hardcover API, read only | **no** | **no** (never) |
| `cover` | Go and web tests with coverage | no | no |

### In GitHub Actions

`.github/workflows/docker.yml` runs three test jobs on every push to main,
side by side: `backend` (`go mod download`, `offline`, `race`), `contract`
and `frontend` (`npm ci`, both type checks, Vitest). Next to them the
`image` job builds the arm64 image without pushing it, which fills the
layer cache; the publish job waits for all four and only then pushes, so
an image is published only when all three test jobs pass. The test jobs get no secrets and
no write permission, and the checkout keeps no token; Hardcover and the
Kobo store are fakes, so failure logs only hold made-up test data. On a
clean Linux runner with 4 cores `race` used to take 6 to 10 minutes,
mostly because every test ran all migrations on its own new database
(about a second each under `-race`). Tests now open their database with
`storetest.Open` (`internal/store/storetest`), which migrates one template
per test binary and copies it; use it in new tests instead of
`store.Open`, except in tests of the migrations themselves.

The WebKit end-to-end tests are not in CI yet: Playwright's Linux WebKit
is further from Safari than the macOS build, and the specs have only just
been made independent of each other. Run `scripts/test.sh e2e` on the
development Mac before a release.

## Layers

| Layer | Where | What it proves |
|-------|-------|----------------|
| Unit (Go) | `server/internal/<pkg>/*_test.go` | pure logic: parsing, matching, scoring, rules, time maths |
| Integration (Go) | same packages, real SQLite in `t.TempDir()` | migrations, queries, triggers, jobs that persist and resume, services end to end inside a package |
| HTTP / contract | `server/internal/api` | every operation in `api/openapi.yaml` through the real router; every response, error and live event validated against the spec |
| Protocol fakes | `internal/hardcover` (fake GraphQL), `internal/kobo` and `internal/api` (fake Kobo store, kobosim) | Hardcover two-way sync, Kobo sync, highlights, without the network |
| Web | `web/src/**/*.test.ts(x)` (Vitest, Testing Library, jsdom) | stores, the event client, hooks with optimistic edits, widgets and pages by behaviour (incl. Review, Hardcover match review, Highlights, Hardcover sync) |
| End to end (WebKit) | `web/e2e/*.spec.ts` (Playwright) | the real server binary on a fresh data folder, driven in WebKit (Safari's engine): upload, book page, shelves, review, search (incl. the results panel staying inside the window), live updates, every page without errors or sideways scrolling from 1440 px down to phones (390 and 320 px), widgets and book page on a phone, where "Open book" ends flush with the text above it |
| Live (opt-in, `-tags live`) | `internal/hardcover/remote_live_test.go` | the real Hardcover API still answers our queries |
| Manual / device | kobosim on the server, the real Kobo, Safari | see below |

### Tests stay offline

A plain `go test ./...` never talks to a real service.

- **Live tests need the build tag `live` and a token.** Without the tag they
  are not even compiled, so a `HARDCOVER_TOKEN` in the environment does
  nothing. With the tag but no token they skip. `scripts/test.sh live` sets
  both; by hand:
  `HARDCOVER_TOKEN=... go test -tags live -run '^TestLive$' -v ./internal/hardcover`.
  A new live test starts with `//go:build live`, sets its own
  `http.Transport` (see `TestLive`) and is added to the `live` target.
- **`scripts/test.sh offline`** (`scripts/check-offline.sh`, also the first
  step of `all`) lists all tests with a dummy token, without and with the
  tag. It fails if `TestLive` shows up without the tag or is missing with
  it, or if a test file without the tag mentions `HARDCOVER_TOKEN`. It runs
  no test.
- **Requests to other machines are refused.** `internal/offline` replaces
  `http.DefaultTransport` in the `TestMain` of every package that uses an
  HTTP client (`api`, `hardcover`, `kobo`, `kobosim`, `cmd/bookserver`).
  Only loopback addresses and `localhost` get through, never over a proxy.
  A refused request fails the run even if the code handled the error;
  fixtures call `offline.Watch(t)` so the failure names the test. A new
  package with an HTTP client needs the same `TestMain`. A client with its
  own `Transport` is not covered, so don't give it one in tests unless it
  is a fake.
- **Background jobs count too.** Linking a book queues a job that downloads
  its cover. `newFixture` answers cover downloads with a fake (`fakeCovers`);
  a test whose work queues more jobs waits for them (`f.idle`) and checks
  their result, or it passes or fails by timing.
- **Fakes refuse what they don't know.** A GraphQL operation that the shared
  Hardcover fakes have no answer for fails the test: add the answer to the
  fake. The Kobo store fakes keep answering 404 or 401 to unknown paths,
  because the server passes on whatever the Kobo asks. The fake Kobo cloud
  for highlights answers 401 without the Kobo's own sign-in.

### Conventions

- Go: standard library `testing` only, no test dependencies. Table-driven
  where it fits. Same-package tests may test unexported functions.
- Databases: `store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))`; the
  migrations run on open. `t.TempDir()` lands in `BookServer/tmp` on the Mac
  because `env.sh` sets `TMPDIR`.
- Test books and images are made in code: `internal/epub/epubtest` builds
  small EPUBs (`epubtest.Make`) and JPEGs (`epubtest.JPEG`). The repository
  is public: no real books, no personal data, no tokens in tests.
- Time: services that depend on the day take `Now` / `Loc` fields
  (`home.Service`, `highlights.Service`); tests set them, with
  `Europe/Vienna` as the owner's zone. Where code calls `time.Now()`
  directly, tests set stored timestamps explicitly instead of sleeping.
- Waiting for background work: poll the real condition with a deadline
  (`apiEnv.waitJob`, `waitFor`), never a fixed sleep. To wait until a
  background watcher listens for events, poll `events.Broker.Subscribers()`.
- Timing and order: many bugs only show when two jobs overlap or finish in
  a certain order. Make that order exact instead of hoping for it:
  `internal/jobs/jobstest.Gate` holds job runs at their start (`Wrap`) or at
  any point a test hook calls `Hold`, tells whether a second job started
  meanwhile (`Started`), and lets the test pick which one goes on first
  (`Release`); `MaxRunning` shows runs that overlapped. Inside `jobs`, the
  `afterClaim` hook holds a worker between claiming a job and starting it.
  Run such tests with two workers, as the server does.
- Hardcover's timing: every `syncFixture` in `internal/hardcover` talks to
  the fake shelf through `f.gate` (`hcgate_test.go`). `Hold` keeps an
  answer (worked out at once) until the test releases it, so a slow
  refresh can land after a push; `LoseAnswer` applies a change but sends
  the server an error, as when the answer is lost; `Rewrite` and `Replace`
  change a request or its answer. `f.shelf.stale = n` makes the next n
  fetches of an entry after an update show it as it was (Hardcover does
  that for a few seconds). The fake gives reviews back as plain text, as
  Hardcover does, so Markdown in a review is tested by default.
- Measurements that check nothing are not tests: they sit behind a build tag
  (`go test -tags measure ./internal/kobo -run TestMeasureSyncLock -v`).
- Tests that run on optional real files (`BOOKSERVER_SAMPLE_EPUBS`) skip
  when the variable is unset, and fail when it names a folder with no books
  (a test that checks nothing must not pass).
- Web: mock the network at `fetch` (`globalThis.fetch = vi.fn(...)`) or with a
  fake `EventSource`; never mock the module under test. Timers with
  `vi.useFakeTimers()`. Assert behaviour (what the user sees, which request
  goes out, what the cache holds), not markup snapshots. `TZ` is fixed to
  `Europe/Vienna` in `web/vitest.config.ts`.
- The web tests' fake server (`web/src/test/http.ts`) is strict. A request
  without a route in `serve()` fails the test when it ends, even if the app
  copes with the error; so does a handler that throws. Handlers written as a
  function end with `return noAnswer(r)`, never with a catch-all answer.
  A request left unanswered on purpose is declared with
  `expectUnmatched(method, path)`, and must then really come.
- For a change the user makes, compare the whole list of `writes()` with the
  expected `write(method, path, body)` entries: that also catches a repeated
  or extra request, a key sent as null instead of left out, and a wrong query.
  An upload form arrives as an object of its fields.
- Web tests are type-checked by `npm run typecheck:test`
  (`web/tsconfig.test.json`) and excluded from the app's `tsc -b`, so a test
  can never break the production build.

## The API contract test

`server/internal/api/contract_test.go` with the harness in
`harness_test.go`:

- `newAPIEnv` wires the whole server as `cmd/bookserver/main.go` does (jobs,
  importer, review queue, Hardcover with a fake GraphQL server, KEPUB, text
  index, Kobo with a fake store, highlights, logs) behind `httptest`.
- `TestAPIContract` seeds through the API like a UI would (uploads, a
  duplicate, a Hardcover token, shelves, a Kobo, a highlight), then calls
  every operation, success and error cases. Each response is validated with
  kin-openapi against `api/openapi.yaml`: the status must be documented, the
  body must match its schema. The spec itself must be a valid OpenAPI
  document.
- It fails if an operation has no successful, conforming call: **a new
  endpoint needs a line in this test.**
- A matching schema is not enough: every call that changes something is
  followed by a read that checks the change was stored (and refused calls
  are checked to have changed nothing). Jobs the run starts must end
  `done` (`c.waitDone`), not merely end. Change to a value that differs
  from the default, or a call that saves nothing passes.
- Every live event published during the run is validated against its
  `*Event` schema, and the main event kinds must have been sent at least once
  (the UI never polls). Each change also expects its own message: take
  `c.mark()` before the call and `c.sent(mark, event, ...)` after it, so a
  change that stops telling open pages is noticed.
- `events_http_test.go`: the SSE stream (hello, increasing ids,
  Last-Event-ID replay, resync, end on shutdown), JSON 404/400 for unknown or
  malformed requests, `/api/openapi.json`.

## What each package's tests cover

The rule each test checks is in a one-line comment above it. In short:

| Package | Covers |
|---------|--------|
| `api` | contract (above); end to end: upload (`import_test`), Kobo life cycle with a fake store (`kobo_test`), highlights with kobosim (`highlights_test`, `kobosim_test`), web highlights to the pretend Kobo and back (`web_highlights_kobo_test`) |
| `cmd/bookserver` | CORS for other UIs, request logging keeps status and Flush, data-folder lock, env defaults |
| `store` | migrations (unique timestamps, up/down), library filters, sorts and counts, shelves (manual order, smart filters, loops), reading-state triggers |
| `jobs` | persist, run, fail, panic, cancel (also right after a claim), resume after restart, progress throttling, task rows |
| `review` | register kinds, add/remove/resolve, unknown items and actions |
| `events` | ids, replay, resync, slow subscribers |
| `logs` | readable lines with unique codes, levels, sink and pruning |
| `config` | data-folder layout as documented |
| `importer` | EPUB/KEPUB only, safe names, identical files skipped, duplicates to review, review actions, no subject tags, printed ISBN, sweep |
| `epub`, `isbnscan`, `htmlclean` | metadata (EPUB 2/3), ISBNs, dates, covers, pages, broken files; ISBN printed in the book; description cleaning |
| `kepub` | conversion, OPF patch, staleness, conversions of one book never overlap |
| `covers`, `palette` | cover/thumbnail files, colours |
| `content`, `search` | text index and query syntax (incl. FTS escaping); search by name, scores |
| `kobo` | sync tokens and receipts (lost answers and rounds, old and unknown tokens, overlapping syncs; `fakekobo_test.go` is a Kobo that keeps its token), entitlements, KEPUB vs EPUB, collections from shelves, removal on the Kobo, reading state rules, annotations without the store; places shared by the Kobos and the web reader (`places_test.go`: who wins, late reports, looks, clocks, what a Kobo is sent); web highlights into Kobo's cloud (`web_highlights_test.go` against `kobotest.Cloud`, which keeps, stamps and pages highlights like the real one: refusals, lost answers, a cloud that loses one, and that nothing else changes) |
| `kobosim` | screen and command helpers; opening a book and answering the question about a newer place |
| `offline` | the guard itself: local only, redirects, the run fails on a refused request |
| `hardcover` | client (auth, 429, quota, timeouts), matching thresholds, two-way sync rules (plan), settings defaults, queue, metadata merge, one-sided books, own reviews (sent only once Hardcover shows them, old and lost answers, plain-text copies) |
| `home`, `highlights` | widgets' maths in Europe/Vienna (DST, midnight, year end, Feb 29), streaks, goals; highlights upsert, 30-day trash, quotes off by default |

## End-to-end tests (WebKit)

`scripts/test.sh e2e` builds the UI and a server binary for this machine,
writes made-up EPUBs (`server/cmd/mkepub`) and runs Playwright
(`web/playwright.config.ts`). Playwright starts the server with an empty
data folder under `$TMPDIR/bookserver-e2e`; no Hardcover token, no Kobo.
Two worktrees can run it at once with a port each (`E2E_PORT=8296 scripts/test.sh
e2e`), which also gives each its own folder.
The tests run one at a time against that one server, but none depends on
another: any file runs alone (`scripts/test.sh e2e 05-live`) and in any
order. Specs import `test` from `helpers.ts`, not from Playwright: it
empties the library before each test and afterwards checks that every job
the test started succeeded, with no failed file. A test adds its books with
`addBooks` and uses the ids it returns; never look a book up by title. On the development Mac
the WebKit build lives in `BookServer/.cache/ms-playwright` (set
`PLAYWRIGHT_BROWSERS_PATH`; the script does when `BS_ROOT` is set).
`helpers.ts` `watchErrors` fails a test on page errors, console errors,
error answers (an unset pref's 404 is expected) and requests without an
answer (except reads cancelled by leaving the page or by newer typing in
the search). `jobsIdle` only waits; `jobDone` and `importedIds` check the
outcome. `06-pages` waits on every page for something that only its loaded
data shows, so a page stuck loading fails.

The web reader's specs are `16-` to `20-`: the page engine alone (with its
own small server), the button, the window, highlights and search, and in
`20-reader-whole` the reader as a whole with nothing answered by the test:
reading through a lost connection, and one book in turn on the web and on a
Kobo (its state calls; the pretend Kobo makes the same trip in
`internal/api/reader_kobo_test.go`).

## Safari benchmark

`scripts/bench-safari.sh <commit>...` times the Library in **real Safari**,
to compare commits, for example before and after a change to the grid:

```sh
scripts/bench-safari.sh d25f9e4 main
scripts/bench-safari.sh --engine webkit --runs 1 main   # a dry run without a window
```

- It makes a production build of each commit and serves it from a small
  local server (`web/bench/run.mjs`) with a made-up library
  (`web/bench/library.ts`): 300 and 1,500 authors, two books each, small
  local covers. No BookServer, no database, no network, so it times the
  web UI only. A request it has no answer for fails the run: add the answer.
- Each of the five runs opens a fresh Safari per build and size. The builds
  take turns in going first. A run makes four round trips from Books to
  Authors and back, then scrolls Books by 100 px in each of 200 frames, so
  every build draws the same rows however fast it is.
- A switch is timed from the click to the first painted frame with cards of
  the other tab, with nothing else running in the page: a frame
  callback between React's drawing slices could slow the switch itself. The
  longest frame therefore comes from one extra round trip, until the page is calm.
- The table shows the median run and, in brackets, the fastest and slowest.
  `--json <file>` keeps every single value (an absolute path, or one
  relative to `web`).
- It drives Safari with `safaridriver`: turn on "Allow remote automation" in
  Safari's developer settings once, **quit Safari** (the script stops if it
  is open, so it never touches a Safari someone is using), and leave the Mac
  alone until it is done. A covered window or low power mode holds frames
  back; the script checks the idle frame rate and stops then.
- `--engine webkit` uses Playwright's headless WebKit. It shows that the
  benchmark works; its numbers are not Safari's.
- It is not a test: no limits, not in `all`, not in GitHub Actions.

## Not automated (and why)

- **Real Safari.** The e2e tests use Playwright's WebKit, which is close to
  Safari but not Safari itself; a real Safari pass (safaridriver) is done
  with the owner watching. Phone layouts are checked in WebKit at 390 and
  320 px, not on a real phone.
- **Real Kobo.** The protocol is tested against fakes and kobosim; the first
  sync on the real Kobo Libra 2 is a manual check.
- **kobosim end to end on the server.** `internal/api/kobosim_test.go`
  runs the same simulator in-process; the copy on the server is for
  watching by hand (`docs/kobosim.md`).
- **The SSE keep-alive `ping`** every 20 s is a fixed ticker; the web
  client's watchdog is tested with fake timers instead.
- **Live Hardcover writes.** `scripts/test.sh live` only reads (about ten
  requests of the daily allowance).
- **Timing that has no injectable clock.** The Kobo handler, the background
  loops (`Start` in kepub, content, palette and hardcover: fixed delays of
  0.5 to 3 s, the Hardcover push debounce and quota reset), the jobs
  progress throttle and the log/trash pruning use the wall clock. Their
  tests poll with a deadline or check ranges; inject a clock before testing
  them more closely.
- **Disk and database write failures** in covers, content and kepub: they
  cannot be forced without changing production code.
- **The kobosim terminal UI** (`Console.Run`, drawing, keys) needs a raw
  terminal; its commands and screen model are tested.
