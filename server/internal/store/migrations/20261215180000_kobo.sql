-- +goose Up
-- KEPUBs and Kobo sync (feat/kobo).

-- How each book's KEPUB was made, to know when it is out of date. The file
-- itself is the book_files row with format 'kepub'. A failed conversion
-- keeps its error here (no file), and is retried when its inputs change.
CREATE TABLE kepub_status (
  book_id       INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  source_sha256 TEXT NOT NULL,   -- the EPUB it was made from
  meta_hash     TEXT NOT NULL,   -- the metadata written into it
  converter     TEXT NOT NULL,   -- kepub.ConverterVersion
  error         TEXT,            -- set when the conversion failed
  updated_at    DATETIME NOT NULL
);

-- One row per Kobo. The token is the secret part of the device's sync URL
-- (api_endpoint in Kobo eReader.conf).
CREATE TABLE kobo_devices (
  id           INTEGER PRIMARY KEY,
  token        TEXT NOT NULL UNIQUE,
  name         TEXT NOT NULL,
  only_shelves TEXT,             -- JSON array of shelf ids; NULL = every book
  user_agent   TEXT,             -- as last seen
  created_at   DATETIME NOT NULL,
  last_sync_at DATETIME
);

-- What each device has been sent. No foreign key to books: a deleted book
-- must still be taken off the device on its next sync.
CREATE TABLE kobo_device_books (
  device_id   INTEGER NOT NULL REFERENCES kobo_devices(id) ON DELETE CASCADE,
  book_uuid   TEXT NOT NULL,
  version     TEXT NOT NULL,      -- hash of the metadata, file and cover sent
  archived    INTEGER NOT NULL DEFAULT 0, -- removed on the device: not sent again
  kobo_status TEXT,               -- status the device last had: ReadyToRead | Reading | Finished
  synced_at   DATETIME NOT NULL,
  PRIMARY KEY (device_id, book_uuid)
);

-- Collections (shelves) each device has been sent.
CREATE TABLE kobo_device_tags (
  device_id INTEGER NOT NULL REFERENCES kobo_devices(id) ON DELETE CASCADE,
  tag_id    TEXT NOT NULL,        -- the Kobo tag id (derived from the shelf id)
  version   TEXT NOT NULL,
  PRIMARY KEY (device_id, tag_id)
);

-- The latest reading state a Kobo reported for a book, as the Kobo has it.
-- reading_states gets the status and progress; this keeps the rest (the
-- exact position) so a new Kobo can open the book where the last one was.
CREATE TABLE kobo_reading (
  book_id           INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  device_id         INTEGER REFERENCES kobo_devices(id) ON DELETE SET NULL,
  status            TEXT NOT NULL,  -- ReadyToRead | Reading | Finished
  progress_percent  REAL,
  content_percent   REAL,
  location          TEXT,           -- JSON {"Value","Type","Source"}
  spent_minutes     INTEGER,
  remaining_minutes INTEGER,
  times_started     INTEGER,
  last_modified     DATETIME NOT NULL
);

-- +goose Down
DROP TABLE kobo_reading;
DROP TABLE kobo_device_tags;
DROP TABLE kobo_device_books;
DROP TABLE kobo_devices;
DROP TABLE kepub_status;
