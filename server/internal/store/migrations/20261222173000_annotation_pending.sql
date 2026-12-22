-- +goose Up
-- Highlight changes a Kobo sent that Kobo's cloud has not confirmed yet
-- (highlights/pending.go). Kept over a restart. No reference to annotations:
-- a deletion can be for one that was never copied here.
CREATE TABLE annotation_pending (
  kobo_id TEXT PRIMARY KEY,
  book_id INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  upload  TEXT NOT NULL,             -- which upload it came with; a newer one takes its place
  removed INTEGER NOT NULL           -- 1: deleted on the Kobo, 0: new or changed there
);
CREATE INDEX annotation_pending_book ON annotation_pending(book_id);

-- +goose Down
DROP TABLE annotation_pending;
