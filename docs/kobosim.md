# Pretend Kobo (kobosim)

`kobosim` is a pretend Kobo e-reader for testing BookServer's Kobo sync
without a real device. It speaks the same protocol a Kobo does (firmware
4.38 headers): start-up (`/v1/initialization`), sign-in, paged library sync
with `X-Kobo-SyncToken` / `X-Kobo-Sync: continue`, KEPUB downloads, covers,
reading state (`PUT /v1/library/<id>/state`) and removing books. It keeps
its own little device (books, collections, progress) and checks what the
server sends: missing fields, wrong sizes, files that are not EPUBs, unknown
sync entries, collections that name unknown books.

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

From another shell: `kobosim cmd read 3 42`.

On bookhost, `scripts/deploy-kobosim.sh` installs it and runs it in the
tmux session `kobosim` (`tmux attach -t kobosim`, detach with Ctrl-b d).

Reading on the pretend Kobo changes the real library (and goes on to
Hardcover like a real Kobo's progress would).
