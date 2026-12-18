-- +goose Up
-- The owner's own Hardcover review per shelf entry, shown on the book page
-- of a Read book (feat/bookpage). Read only here; never written back.
ALTER TABLE hc_user_books ADD COLUMN review TEXT;           -- plain text (review_raw), paragraphs split by blank lines
ALTER TABLE hc_user_books ADD COLUMN reviewed_at DATETIME;
ALTER TABLE hc_user_books ADD COLUMN review_spoilers INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE hc_user_books DROP COLUMN review_spoilers;
ALTER TABLE hc_user_books DROP COLUMN reviewed_at;
ALTER TABLE hc_user_books DROP COLUMN review;
