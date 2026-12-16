# BookServer

> **Built with AI.** This project is written almost entirely by Claude, an AI model by Anthropic. It is a personal project, shared as is.

A self-hosted book server for one reader: a cover-first library for your EPUBs, two-way reading sync with [Hardcover](https://hardcover.app), and wireless sync to Kobo e-readers.

![BookServer home page: continue reading, now reading, reading goal and up next widgets](docs/screenshots/home.jpg)

## What it does

- **Library:** upload EPUB or KEPUB files; covers, authors, series and shelves, with duplicates flagged for review.
- **Hardcover:** matches books, fills in metadata, and keeps reading status, ratings and dates in sync both ways.
- **Kobo:** books arrive on the Kobo as KEPUBs, shelves become collections, and reading progress comes back.
- **Home:** a page of widgets for what you are reading, what is next, goals and stats.

## Built with

Go (single binary, SQLite) and a React + TypeScript web UI, behind a documented REST API (`api/openapi.yaml`).

## Run with Docker

Every push to `main` builds an image for 64-bit Raspberry Pi (`linux/arm64`) and PCs (`linux/amd64`) and publishes it to the GitHub Container Registry as `ghcr.io/weisseteetasse/bookserver`, tagged `latest` and with the short commit id.

```bash
docker run -d --name bookserver --restart unless-stopped \
  -p 8200:8200 -v bookserver-data:/data \
  ghcr.io/weisseteetasse/bookserver:latest
```

Then open `http://<your-host>:8200`. Everything the server keeps (database, books, covers, logs) lives in `/data`, so keep that volume when you update.

With Docker Compose (`compose.yaml`):

```yaml
services:
  bookserver:
    image: ghcr.io/weisseteetasse/bookserver:latest
    restart: unless-stopped
    network_mode: host         # see the Kobo note below
    volumes:
      - ./data:/data
    environment:
      TZ: Etc/UTC              # your time zone, e.g. Europe/London
      BOOKSERVER_WORKERS: "2"  # background jobs that run at the same time
```

The server runs as user id 1000. If you mount a host folder as in the Compose example, give it to that user first: `sudo chown -R 1000:1000 ./data`. To update, run `docker compose pull && docker compose up -d`.

For Kobo sync, the Kobo page shows a sync link built from the server's own network addresses. Inside Docker's default network those are internal container addresses, so use `network_mode: host` (Linux only), or replace the address in the link with your host's address yourself.

To build the image yourself: `docker build -t bookserver .`
