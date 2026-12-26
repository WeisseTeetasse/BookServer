-- +goose Up
-- Books the owner put on (wanted = 1) or took off (0) the "Up next" list on
-- the book page, waiting to be sent to Hardcover (hardcover/upnextadd.go). A
-- book that is not linked yet waits here until it is. A row goes once
-- Hardcover has it; what is on the list is then in hc_list_books.
CREATE TABLE hc_up_next_queue (
  book_id    INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  wanted     INTEGER NOT NULL CHECK (wanted IN (0, 1)),
  change_no  INTEGER NOT NULL DEFAULT 1, -- counts changes, to notice one made while a request is out
  next_at    DATETIME NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  last_error TEXT
);

-- +goose Down
DROP TABLE hc_up_next_queue;
