-- +goose Up
-- The spoiler mark of the Hardcover review the form showed, beside its text
-- (hc_text): a mark changed there meanwhile is not overwritten unseen. NULL:
-- written before this was kept, so only the text is compared.
ALTER TABLE own_reviews ADD COLUMN hc_spoilers INTEGER;

-- +goose Down
ALTER TABLE own_reviews DROP COLUMN hc_spoilers;
