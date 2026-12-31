# BookServer

> **Built with AI.** This project is written almost entirely by Claude, an AI model by Anthropic. It is a personal project, shared as is.

A self-hosted book server for one reader: a cover-first library for your EPUBs, two-way reading sync with [Hardcover](https://hardcover.app), and wireless sync to Kobo e-readers.

![BookServer home page: the current book over a landscape in its cover's colours, with up next and stats widgets](docs/screenshots/home.jpg)

**New: read in the browser.** *Open book* picks up at the exact sentence where your Kobo stopped and hands your place back, on Mac, iPhone and iPad.
Pages turn like on the Kobo, with contents, search, highlights and notes, in light, sepia or dark.

## Stand-out features

- **Two-way Hardcover sync:** matched books get their details and covers from Hardcover. Status, rating and dates sync both ways; matches it is unsure about wait for your decision.
- **Reads the ISBN inside the book:** the ISBN in an EPUB's file details is often missing or wrong, so BookServer finds the one printed in the book's own pages and uses it to match the right book on Hardcover. Title and author are checked too.
- **Wireless Kobo sync:** every EPUB is converted to KEPUB and sent to your Kobo over Wi-Fi. Shelves become collections, reading progress and highlights come back, and the Kobo store keeps working.
- **Complete chapter lists:** many EPUBs list only some of their chapters, or none by name. BookServer finds the missing ones in the book itself and nests them under their parts, on the Kobo and in the browser. Your original file stays untouched.
- **Book pages with real numbers:** pages left, time left, your pace and a finish forecast, next to the whole series and more by the same author. A finished book looks back at your highlights, your longest and your usual day, and every day you read it.
- **Search inside your books:** press ⌘K to find books, authors, shelves and settings, or any passage in the text of your library.
- **Smart shelves:** save a library filter as a shelf that keeps itself up to date, on the Kobo too.
- **Easy import:** drop EPUB or KEPUB files onto the library. Identical files are skipped and suspected duplicates are flagged for review.
- **Small and fast:** one Go program with SQLite that runs on a Raspberry Pi. Heavy work happens in the background with live progress. There is no login, so keep it on your home network.

## Screenshots

**Reading in the browser**

![The web reader on a computer: two pages of an open book](docs/screenshots/reader.jpg)

<p>
  <img src="docs/screenshots/reader-phone-light.jpg" width="300" alt="The reader on a phone, with its toolbar and page slider">
  <img src="docs/screenshots/reader-phone-dark.jpg" width="300" alt="The reader on a phone in dark mode">
</p>

**Library**

![Library page: a grid of book covers with filters for reading status](docs/screenshots/library.jpg)

**A book you are reading**

![Book page of a book being read: progress, pages and time left, pace and finish forecast, with the series below](docs/screenshots/book-reading.jpg)

**A book you have read**

![Book page of a finished book: star rating, start and finish dates, days and pace, with the series below](docs/screenshots/book-read.jpg)

## Built with

Go (single binary, SQLite) and a React + TypeScript web UI, behind a documented REST API (`api/openapi.yaml`).

## Run with Docker

Every push to `main` builds an image for 64-bit Raspberry Pi (`linux/arm64`) and publishes it to the GitHub Container Registry as `ghcr.io/weisseteetasse/bookserver`, tagged `latest` and with the short commit id.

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

For Kobo sync, the Kobo page shows a sync link built from the server's own network addresses. Inside Docker's default network those are internal container addresses, so use `network_mode: host` (Linux only), or set `BOOKSERVER_PUBLIC_URL` to the address the Kobo reaches the server at, for example `http://192.0.2.3:8200`. Set it too if a proxy in front of the server does not send `X-Forwarded-*` headers.

To build the image yourself: `docker build -t bookserver .`
