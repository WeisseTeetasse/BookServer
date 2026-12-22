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

Every command is always listed above the sync log (`help` shows them with examples).

```text
╭────────────────────────────────────────────╮ ── COMMANDS ─────────────────────────────────────────────────────────────────────────────────
│ 20:06                        Wi-Fi ▂▄▆ 82% │ sync                  sync now ("Sync now")     library [page]        all books
│ ┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄ │ read <#> <percent>    read up to a percent      next | prev           turn the page
│ CONTINUE READING                           │ finish <#>            mark a book finished      collections           list collections
│ ▣ #2 Against All Gods                      │ unread <#>            mark a book unread (0%)   collection <#>        books in a collection
│   Miles Cameron                            │ remove <#>            remove a book             book <#>              one book's details
│   █████████████░░░░░░░░░░░░░░░░░░░░░  37%  │ highlight <#> [words] highlight a sentence      auto <minutes>|off    sync by itself
│ ▣ #31 Eden's Revenge                       │ note <#> <your note>  highlight with a note     status                device and server deta…
│   Barry Kirwan                             │ bookmark <#>          bookmark a place          reset yes             factory reset
│   ███████████████████░░░░░░░░░░░░░░░  56%  │ unhighlight <id>      delete a highlight        help                  this list with more de…
│ ▣ #50 God’s Junk Drawer                    │ highlights [#]        list highlights           quit                  stop the pretend Kobo
│   Peter Clines                             │ home                  home screen
│   ███████████████░░░░░░░░░░░░░░░░░░░  44%  │ ── SYNC LOG ─────────────────────────────────────────────────────────────────────────────────
│   … and 3 more                             │
│                                            │
│ RECENTLY ADDED                             │
│ 117       Written on the Dark — Guy Gavri… │
│ 116       World Walkers — Neal Asher       │
│ 115       Wind and Truth — Brandon Sander… │
│ 114       What Moves the Dead — T. Kingfi… │
│ 113 ✓     Whalesong — Miles Cameron        │
│                                            │
│ 117 books · 6 reading · 7 finished         │
│ Last sync: just now                        │
│                                            │
│                                            │
│                                            │
│                                            │
│                                            │
│                                            │
│                                            │ 20:06:21   Pretend Kobo "Mock Kobo" (367baa6-dirty) for http://127.0.0.1:8200. Control API on
│                                            │            127.0.0.1:8210.
│ ┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄┄ │ 20:06:21   Type help for the commands. Detach from tmux with Ctrl-b d.
│     [Home]    Library     Collections      │ 20:06:22 ▶ api: status
╰────────────────────────────────────────────╯ 20:06:22 ▶ api: home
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
sync link. Commands: `sync`, `read <#> <percent> [minutes]`, `open <#>`,
`yes`, `no`, `turn [percent]`, `close [minutes]`, `finish <#>`,
`unread <#>`, `remove <#>`, `home`, `library [page]`, `next`, `prev`,
`collections`, `collection <#>`, `book <#>`, `auto <minutes>|off`,
`status`, `reset yes`, `help`, `quit`.

Reading takes 3 minutes a percent unless `read` says how many: `read 3 2 4` is
a four-minute look into book 3, which leaves it Want to read.

`open` asks BookServer for the book's state, like a real Kobo. If that is
newer and at another place, the Kobo asks whether to go there: `yes` or `no`.
`turn` reads on, `close` reports the place, also when no page was turned:

    open 3        "Two Lamps" is at 9% here. Go to the newer place at 29%? (yes or no)
    yes
    turn 35
    close 12

Highlights: `highlight <#> [words]` (a sentence with those words, or a
random one, taken from the book's KEPUB), `note <#> <your note>`,
`bookmark <#>`, `unhighlight <id>`, `highlights [#]`. They go to
BookServer on the next `sync`, like a real Kobo: PATCH, checkforchanges,
then GET for books the server says changed. A GET answer replaces the
book's set on the device, so a server that sends too little makes it lose
highlights; the pretend Kobo logs that as "LOST" (the test fails on it).

From another shell: `kobosim cmd read 3 42`.

On bookhost, `scripts/deploy-kobosim.sh` installs it and runs it in the
tmux session `kobosim` (`tmux attach -t kobosim`, detach with Ctrl-b d).

Reading on the pretend Kobo changes the real library (and goes on to
Hardcover like a real Kobo's progress would).
