-- +goose Up
-- Single highlights sent to Hardcover by hand (feat/highlight-send).
-- hc_choice: NULL follows the "Quotes to Hardcover" setting; 'send' was sent
-- by hand and stays there whatever the setting; 'skip' was taken off
-- Hardcover by hand and is not sent again by the setting.
ALTER TABLE annotations ADD COLUMN hc_choice TEXT CHECK (hc_choice IN ('send', 'skip'));
ALTER TABLE annotations ADD COLUMN hc_sent_at DATETIME; -- when the quote was added

-- +goose Down
ALTER TABLE annotations DROP COLUMN hc_sent_at;
ALTER TABLE annotations DROP COLUMN hc_choice;
