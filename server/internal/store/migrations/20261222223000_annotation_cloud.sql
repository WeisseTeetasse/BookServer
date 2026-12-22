-- +goose Up
-- What Kobo's cloud has of the highlights made in the web reader
-- (highlights/tokobo.go). A row here that differs from the highlight itself is
-- a change still to be sent. No row: never sent.
CREATE TABLE annotation_cloud (
  annotation_id INTEGER PRIMARY KEY REFERENCES annotations(id) ON DELETE CASCADE,
  in_cloud      INTEGER NOT NULL DEFAULT 0, -- 1: the cloud has it
  note          TEXT,                       -- the note it has there
  sent_at       DATETIME,                   -- last taken from here
  on_kobo_at    DATETIME,                   -- a Kobo fetched it as it is in the cloud
  refused       INTEGER NOT NULL DEFAULT 0, -- how often the cloud turned the change down
  problem       TEXT                        -- why it is not there, for people
);

-- +goose Down
DROP TABLE annotation_cloud;
