-- +goose Up
-- Receipts for Kobo sync answers (owner, 2026-12-19).
--
-- A sync answer can get lost (Wi-Fi drops, the Kobo falls asleep). So every
-- answer carries a receipt number in its sync token, and what it holds counts
-- as on the Kobo only once the Kobo comes back with that number: a lost answer
-- never changes the token on the Kobo. kobo_device_books and kobo_device_tags
-- are what the Kobo confirmed; kobo_sync_pending is what is on the way.
ALTER TABLE kobo_devices ADD COLUMN sync_issued INTEGER NOT NULL DEFAULT 0; -- last receipt given out
ALTER TABLE kobo_devices ADD COLUMN sync_confirmed INTEGER;                 -- last receipt the Kobo came back with; NULL = none

-- What the last answer to each device held. The device's next sync either
-- confirms the rows (they move to the tables above) or drops them (the answer
-- was lost; what is still needed is sent again). No foreign key to books, as
-- in kobo_device_books.
CREATE TABLE kobo_sync_pending (
  device_id   INTEGER NOT NULL REFERENCES kobo_devices(id) ON DELETE CASCADE,
  receipt     INTEGER NOT NULL,   -- the answer it went out with
  kind        TEXT NOT NULL CHECK (kind IN ('book', 'tag')),
  item        TEXT NOT NULL,      -- book uuid or Kobo tag id
  op          TEXT NOT NULL CHECK (op IN ('put', 'delete', 'status')),
  version     TEXT,               -- put: the version sent
  kobo_status TEXT,               -- book put and status: ReadyToRead | Reading | Finished
  sent_at     DATETIME NOT NULL,
  PRIMARY KEY (device_id, receipt, kind, item, op)
);
CREATE INDEX kobo_sync_pending_item ON kobo_sync_pending (device_id, kind, item);

-- +goose Down
DROP TABLE kobo_sync_pending;
ALTER TABLE kobo_devices DROP COLUMN sync_confirmed;
ALTER TABLE kobo_devices DROP COLUMN sync_issued;
