-- +goose Up
-- Highlights, notes and bookmarks from the Kobo (feat/highlights).
--
-- They come only from the Kobo (its annotation sync, or a one-time import of
-- its database). kobo_json is the annotation exactly as the Kobo sent it and
-- is handed back unchanged when a Kobo asks for it.
CREATE TABLE annotations (
  id               INTEGER PRIMARY KEY,
  kobo_id          TEXT NOT NULL UNIQUE,   -- the Kobo's annotation id (uuid)
  book_id          INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  device_id        INTEGER REFERENCES kobo_devices(id) ON DELETE SET NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('highlight', 'note', 'bookmark')),
  text             TEXT NOT NULL DEFAULT '', -- the highlighted words
  note             TEXT,                     -- what was typed on the Kobo
  color            TEXT,                     -- colour Kobos only
  chapter_title    TEXT,
  chapter_file     TEXT,
  chapter_progress REAL,
  position         REAL,                     -- 0..1 through the whole book
  page_label       TEXT,                     -- printed page ("xii", "123") or estimate ("123")
  page_source      TEXT CHECK (page_source IN ('print', 'estimate')),
  starred          INTEGER NOT NULL DEFAULT 0,
  kobo_json        TEXT NOT NULL,
  kobo_modified_at DATETIME NOT NULL,        -- clientLastModifiedUtc
  created_at       DATETIME NOT NULL,        -- first seen here (or created on the Kobo, from an import)
  updated_at       DATETIME NOT NULL,
  -- Deleted on the Kobo ('kobo') or here ('user'). Kept in the trash for
  -- 30 days; rows deleted here stay afterwards (hidden) so a Kobo that asks
  -- still gets them and does not lose them.
  deleted_at       DATETIME,
  deleted_by       TEXT CHECK (deleted_by IN ('kobo', 'user')),
  purged           INTEGER NOT NULL DEFAULT 0, -- out of the trash for good (user deletions only)
  hc_journal_id    INTEGER,                  -- Hardcover reading journal entry (quote)
  hc_hash          TEXT                      -- what was last sent to Hardcover
);
CREATE INDEX annotations_book ON annotations(book_id, position);
CREATE INDEX annotations_recent ON annotations(created_at);

-- Which Kobo books' annotations were already copied from the Kobo cloud
-- (store proxy on), so existing highlights are fetched once.
CREATE TABLE annotation_books (
  book_id    INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  kobo_etag  TEXT,
  fetched_at DATETIME NOT NULL
);

-- The Kobo's own device id (x-kobo-deviceid), to know which Kobo sent an
-- annotation when it calls without its sync token.
ALTER TABLE kobo_devices ADD COLUMN kobo_device_id TEXT;

-- +goose Down
ALTER TABLE kobo_devices DROP COLUMN kobo_device_id;
DROP TABLE annotation_books;
DROP TABLE annotations;
