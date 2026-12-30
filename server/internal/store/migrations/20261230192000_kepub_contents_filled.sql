-- +goose Up
-- Whether a book's KEPUB has a contents list BookServer filled in (the EPUB's
-- own one lacked chapters). NULL: made before this was recorded, or failed;
-- internal/kepub works it out from the two files once.
ALTER TABLE kepub_status ADD COLUMN contents_filled INTEGER;

-- +goose Down
ALTER TABLE kepub_status DROP COLUMN contents_filled;
