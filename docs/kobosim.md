# Pretend Kobo (kobosim)

`kobosim` is a pretend Kobo e-reader for testing BookServer's Kobo sync
without a real device. It speaks the same protocol a Kobo does (firmware
4.38 headers): start-up (`/v1/initialization`), sign-in, paged library sync
with `X-Kobo-SyncToken` / `X-Kobo-Sync: continue`, KEPUB downloads, covers,
reading state (`PUT /v1/library/<id>/state`) and removing books. It keeps
its own little device (books, collections, progress) and checks what the
server sends: missing fields, wrong sizes, files that are not EPUBs, unknown
sync entries, collections that name unknown books.

## What it looks like

```text
╭────────────────────────────────────────────╮ ── SYNC LOG ─────────────────────────────────────────────────────────────
│ 17:59                        Wi-Fi ▂▄▆ 82% │
│ ┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄ │
│ CONTINUE READING                           │
│ ▣ #2 Against All Gods                      │
│   Miles Cameron                            │
│   ████████████░░░░░░░░░░░░░░░░░░░░░░  36%  │
│ ▣ #31 Eden's Revenge                       │
│   Barry Kirwan                             │
│   ████████████████████████████░░░░░░  81%  │
│ ▣ #50 God’s Junk Drawer                    │
│   Peter Clines                             │
│   ██████████░░░░░░░░░░░░░░░░░░░░░░░░  30%  │
│   … and 3 more                             │
│                                            │
│ RECENTLY ADDED                             │
│ 117       Written on the Dark — Guy Gavri… │
│ 116       World Walkers — Neal Asher       │
│ 115       Wind and Truth — Brandon Sander… │
│ 114       What Moves the Dead — T. Kingfi… │
│ 113 ✓     Whalesong — Miles Cameron        │
│                                            │ 17:59:49   Pretend Kobo "Mock Kobo" (535c807) for http://127.0.0.1:8200.
│ 117 books · 6 reading · 7 finished         │            Control API on 127.0.0.1:8210.
│ Last sync: just now                        │ 17:59:49   Type help for the commands. Detach from tmux with Ctrl-b d.
│                                            │ 17:59:49 ▶ api: status
│                                            │ 17:59:54 ▶ api: home
│                                            │ 17:59:59 ▶ api: sync
│                                            │ 17:59:59   Sync started.
│                                            │ 17:59:59   Start-up: BookServer sent 4 addresses.
│                                            │ 17:59:59 ✓ Sync done in 0.6s: nothing new. 117 book(s) on the device.
│ ┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄ │ 17:59:59 ▶ api: read 2 36
│     [Home]    Library     Collections      │ 17:59:59 ✓ "Against All Gods" is now reading (36%); sent to BookServer.
╰────────────────────────────────────────────╯ 17:59:59 ▶ api: home
kobo>
```

## Pieces

- `internal/kobosim/device.go`: the device and the protocol. No UI.
- `internal/kobosim/sim.go`: commands (`Exec`) and what the screen shows
  (`View`). Every front end goes through this.
- `internal/kobosim/screen.go`: draws the device screen as text.
- `internal/kobosim/console.go`: the text front end (screen, sync log,
  command line) for a terminal / tmux.
- `internal/kobosim/control.go`: the control API (localhost only):
  `POST /cmd` (a command line), `GET /status` (device state + view, enough
  to draw a web version of the screen later), `GET /log?n=`.
- `internal/api/kobosim_test.go`: the pretend Kobo against a whole
  BookServer (part of `go test ./...`).

## Running

    kobosim -server http://127.0.0.1:8200 -data ./kobosim-data

It finds (or adds) a Kobo called "Mock Kobo" on BookServer and uses its
sync link. Commands: `sync`, `read <#> <percent>`, `finish <#>`,
`unread <#>`, `remove <#>`, `home`, `library [page]`, `next`, `prev`,
`collections`, `collection <#>`, `book <#>`, `auto <minutes>|off`,
`status`, `reset yes`, `help`, `quit`.

Highlights: `highlight <#> [words]` (a sentence with those words, or a
random one, taken from the book's KEPUB), `note <#> <your note>`,
`bookmark <#>`, `unhighlight <id>`, `highlights [#]`. They go to
BookServer on the next `sync`, like a real Kobo: checkforchanges, PATCH,
then GET for books the server says changed. A GET answer replaces the
book's set on the device, so a server that sends too little makes it lose
highlights; the pretend Kobo logs that as "LOST" (the test fails on it).

From another shell: `kobosim cmd read 3 42`.

On bookhost, `scripts/deploy-kobosim.sh` installs it and runs it in the
tmux session `kobosim` (`tmux attach -t kobosim`, detach with Ctrl-b d).

Reading on the pretend Kobo changes the real library (and goes on to
Hardcover like a real Kobo's progress would).
