# BookServer

Self-hosted book library: EPUB library, Hardcover metadata and reading sync, Kobo sync.

## Layout

| Folder    | What                                                                 |
|-----------|----------------------------------------------------------------------|
| `server/` | Go server: the whole application. Every feature lives behind the API. |
| `web/`    | Default UI (React + TypeScript + Vite). A client of the API, nothing more. |
| `docs/`   | API contract (OpenAPI) and design notes.                              |
| `deploy/` | Files installed on the host (systemd unit, etc).                     |
| `scripts/`| Build and deploy helpers.                                            |

## Rules

- **The UI is replaceable.** No business logic in `web/`. Anything a UI needs is an
  API endpoint or an event, documented in the OpenAPI contract.
- **Never block the UI.** Slow work (imports, conversion, metadata lookups) runs as a
  background job and reports progress through the event stream.
- **All data in one folder.** The server reads and writes only inside its data directory.
- **Multiuser-ready.** Per-user data carries a `user_id`, even though there is one user today.

## Development on the Mac

Everything stays inside `/path/to/BookServer`. Source the env file first, so
Go and npm caches, temp files and config writes stay inside the folder:

```sh
source /path/to/BookServer/env.sh
```
