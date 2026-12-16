# Logging

The server writes one readable sentence per event. Every line goes to
stderr (the system journal under systemd) and into the database, where the
app's log page (Activity → Log, `GET /api/logs`) shows it for 14 days.

```
journalctl -u bookserver -f            # follow
journalctl -u bookserver -p warning    # problems and errors only
journalctl -u bookserver --since today | grep KOB-
```

A line looks like this:

```
Imported "Dune" from "Dune - Frank Herbert.epub". [IMP-110 book=42 job=7]
Warning: Could not convert "Dune" to KEPUB for the Kobo: zip: not a valid zip file [KEP-210 book=42 job=9]
```

The sentence is for people. The bracket is for tracing: the **code** names
the one place in the server that wrote the line (`grep -rn '"IMP-110"'
server/`), followed by ids and details.

## Writing log lines

Use `log/slog` as usual:

```go
slog.InfoContext(ctx, fmt.Sprintf("Imported %q from %q.", title, file), "code", "IMP-110", "book", id)
slog.WarnContext(ctx, "Could not look up a book on Hardcover", "code", "HC-210", "book", id, "err", err)
```

- The message is a full sentence someone who doesn't know the code can
  understand. Name books by title where you have it.
- `code` is `PREFIX-NNN`, unique in the code base (a test checks). The
  prefix picks the area: SYS server, HTTP requests, JOB jobs, IMP import,
  KEP KEPUB, THM thumbnails, PAL cover colours, LIB library, REV review,
  HC Hardcover, HCS Hardcover sync, KOB Kobo, SRC search, LOG the log itself
  (`internal/logs.Areas`).
- Numbers: 0xx start-up, shutdown and changes the owner made in the app, 1xx normal events,
  2xx problems the server works around, 9xx errors / bugs.
- `err` is appended to the message (`…: <error>`). `book` and `job` are ids
  the log page can filter and link. Everything else becomes a detail.
- Inside a job, log with the job's `ctx` (`slog.InfoContext(ctx, …)`): the
  line carries the job id automatically.

## Levels

| Level | Use for | Journal priority |
|-------|---------|------------------|
| error | something broke and needs a look (often a bug) | err |
| warn  | a problem the server worked around (a file it could not read, a service that did not answer) | warning |
| info  | what happened: imports, syncs, downloads, settings changes, jobs finishing | info |
| debug | every request, per-book steps, things that happen constantly | debug |

The recording level is set on the log page (stored in `settings`,
`log_level`) and applies at once. Starting the server with `-debug` or
`BOOKSERVER_DEBUG=1` records everything until the next restart.

## Storage

`log_entries` in SQLite, written in batches at most once a second, pruned
after 14 days. Each stored batch is also sent as one `log` event on the
live stream. Reading the log (`GET /api/logs`) is never logged itself.
