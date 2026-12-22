-- +goose Up
-- A reading place goes from the web reader to the Kobos and back
-- (internal/kobo/places.go).

-- Whose place kobo_reading holds: kobo_devices.id, or -1 for the web reader.
-- device_id stays the Kobo that reported last. NULL (rows from before): device_id.
ALTER TABLE kobo_reading ADD COLUMN source_key INTEGER;

-- source_key -2: a place a reader window sent late, when another had moved on.
-- When the source last said anything about the book. `at` is when it came to
-- the place: a Kobo reports a book also when it is closed with no page turned.
-- `share` is now set for the web's sentences too.
ALTER TABLE reading_places ADD COLUMN reported_at DATETIME;

-- The place this window last reported as read, to tell a turned page from a
-- window that was only shown and hidden again.
ALTER TABLE web_reading_sessions ADD COLUMN file TEXT NOT NULL DEFAULT '';
ALTER TABLE web_reading_sessions ADD COLUMN span TEXT NOT NULL DEFAULT '';
ALTER TABLE web_reading_sessions ADD COLUMN share REAL;

-- The places Kobos reported so far, so that the next report of an unmoved
-- Kobo is not taken for reading. A file named "<book>!OEBPS!a.xhtml" is
-- OEBPS/a.xhtml (kobo.pagePath).
INSERT OR IGNORE INTO reading_places (book_id, source_key, file, span, percent, at, reported_at)
  SELECT book_id, device_id, CASE WHEN instr(source, '!') = 0 THEN source
      ELSE replace(ltrim(substr(source, instr(source, '!')), '!'), '!', '/') END,
    span, progress_percent, last_modified, last_modified FROM (
    SELECT kr.*, json_extract(location, '$.Source') AS source, json_extract(location, '$.Value') AS span
    FROM kobo_reading kr WHERE device_id IS NOT NULL AND json_valid(location))
  WHERE source <> '' AND span LIKE 'kobo.%';

-- The time of the web's place a Kobo has, or that is on the way to it.
ALTER TABLE kobo_device_books ADD COLUMN place_at DATETIME;

-- op 'place': a book's place from the web, on its way to the Kobo.
CREATE TABLE kobo_sync_pending__rebuild (
  device_id   INTEGER NOT NULL REFERENCES kobo_devices(id) ON DELETE CASCADE,
  receipt     INTEGER NOT NULL,   -- the answer it went out with
  kind        TEXT NOT NULL CHECK (kind IN ('book', 'tag')),
  item        TEXT NOT NULL,      -- book uuid or Kobo tag id
  op          TEXT NOT NULL CHECK (op IN ('put', 'delete', 'status', 'place')),
  version     TEXT,               -- put: the version sent
  kobo_status TEXT,               -- book put, status and place: ReadyToRead | Reading | Finished
  sent_at     DATETIME NOT NULL,
  opened_at   DATETIME,           -- opened before a sync confirmed the entry
  file_sha256 TEXT,               -- put: the file sent
  place_at    DATETIME,           -- put (new book) and place: the time of the web's place sent
  PRIMARY KEY (device_id, receipt, kind, item, op)
);
INSERT INTO kobo_sync_pending__rebuild (device_id, receipt, kind, item, op, version, kobo_status, sent_at, opened_at, file_sha256)
  SELECT device_id, receipt, kind, item, op, version, kobo_status, sent_at, opened_at, file_sha256 FROM kobo_sync_pending;
DROP TABLE kobo_sync_pending;
ALTER TABLE kobo_sync_pending__rebuild RENAME TO kobo_sync_pending;
CREATE INDEX kobo_sync_pending_item ON kobo_sync_pending (device_id, kind, item);

-- +goose StatementBegin
CREATE TRIGGER reading_places_device_delete AFTER DELETE ON kobo_devices
BEGIN
  DELETE FROM reading_places WHERE source_key = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER reading_places_device_delete;
CREATE TABLE kobo_sync_pending__rebuild (
  device_id   INTEGER NOT NULL REFERENCES kobo_devices(id) ON DELETE CASCADE,
  receipt     INTEGER NOT NULL,
  kind        TEXT NOT NULL CHECK (kind IN ('book', 'tag')),
  item        TEXT NOT NULL,
  op          TEXT NOT NULL CHECK (op IN ('put', 'delete', 'status')),
  version     TEXT,
  kobo_status TEXT,
  sent_at     DATETIME NOT NULL,
  opened_at   DATETIME,
  file_sha256 TEXT,
  PRIMARY KEY (device_id, receipt, kind, item, op)
);
INSERT INTO kobo_sync_pending__rebuild (device_id, receipt, kind, item, op, version, kobo_status, sent_at, opened_at, file_sha256)
  SELECT device_id, receipt, kind, item, op, version, kobo_status, sent_at, opened_at, file_sha256 FROM kobo_sync_pending WHERE op <> 'place';
DROP TABLE kobo_sync_pending;
ALTER TABLE kobo_sync_pending__rebuild RENAME TO kobo_sync_pending;
CREATE INDEX kobo_sync_pending_item ON kobo_sync_pending (device_id, kind, item);
ALTER TABLE kobo_device_books DROP COLUMN place_at;
ALTER TABLE web_reading_sessions DROP COLUMN share;
ALTER TABLE web_reading_sessions DROP COLUMN span;
ALTER TABLE web_reading_sessions DROP COLUMN file;
ALTER TABLE reading_places DROP COLUMN reported_at;
ALTER TABLE kobo_reading DROP COLUMN source_key;
