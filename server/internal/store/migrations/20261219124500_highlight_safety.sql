-- +goose Up
-- Kobo highlight safety (pass-2 review P2-B).
--
-- hc_book_id: the Hardcover book a highlight's quote was added to. When the
-- library book is linked to another Hardcover book later, the quote is taken
-- off the old one and added to the new one (BS-24). NULL with a quote: sent
-- before this column existed (book unknown).
ALTER TABLE annotations ADD COLUMN hc_book_id INTEGER;

-- What a book's highlight positions and page numbers were worked out from
-- (its file and page count). When either changes, they are worked out again
-- (BS-27). A book with highlights and no row here is worked out once.
CREATE TABLE annotation_locations (
  book_id     INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  located_key TEXT NOT NULL,     -- "<file sha256>|<page count>"
  located_at  DATETIME NOT NULL
);

-- +goose Down
DROP TABLE annotation_locations;
ALTER TABLE annotations DROP COLUMN hc_book_id;
