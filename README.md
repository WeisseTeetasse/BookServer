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
