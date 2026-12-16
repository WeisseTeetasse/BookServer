# BookServer

Self-hosted book library: EPUB library, Hardcover metadata and reading sync, Kobo sync.

![BookServer home page: continue reading, now reading, reading goal and up next widgets over the Vista landscape](docs/screenshots/home.jpg)

## Layout

| Folder    | What                                                                 |
|-----------|----------------------------------------------------------------------|
| `server/` | Go server: the whole application. Every feature lives behind the API. |
| `web/`    | Default UI (React + TypeScript + Vite). A client of the API, nothing more. |
| `api/`    | `openapi.yaml`: the API contract. Server and UI code are generated from it. |
| `docs/`   | Architecture and conventions (`docs/architecture.md`).               |
| `deploy/` | Files installed on the host (systemd unit, etc).                     |
| `scripts/`| Build and deploy helpers.                                            |

## Testing Kobo sync without a Kobo

`kobosim` is a pretend Kobo with a text screen, a live sync log and commands
(`sync`, `read 3 42`, `finish 3`, `unread 3`). See [docs/kobosim.md](docs/kobosim.md).

## Rules

- **The UI is replaceable.** No business logic in `web/`. Anything a UI needs is an
  API endpoint or an event, documented in the OpenAPI contract.
- **Never block the UI.** Slow work (imports, conversion, metadata lookups) runs as a
  background job and reports progress through the event stream.
- **All data in one folder.** The server reads and writes only inside its data directory.
- **Single user.** No accounts, no login.

## Development on the Mac

Everything stays inside `/path/to/BookServer`. Source the env file first, so
Go and npm caches, temp files and config writes stay inside the folder:

```sh
source /path/to/BookServer/env.sh
```

Then see `docs/architecture.md` for the commands (`scripts/gen.sh`, `dev.sh`,
`build.sh`, `deploy.sh`) and the conventions every feature follows.

## Running

bookhost: http://bookhost:8200/ (systemd unit `bookserver`, data in `/opt/bookserver/data`).
