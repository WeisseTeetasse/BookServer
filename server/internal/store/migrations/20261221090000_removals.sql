-- +goose Up
-- These facts outlive the local book. Keep fractional pages until daily aggregation.
CREATE TABLE removed_reading(book_id INTEGER NOT NULL, at DATETIME NOT NULL, pages REAL NOT NULL, minutes INTEGER NOT NULL);
CREATE INDEX removed_reading_at ON removed_reading(at);
CREATE TABLE removed_minutes(book_id INTEGER PRIMARY KEY, minutes INTEGER NOT NULL);
-- The queue belongs to the cached account and is cleared by switchUser.
CREATE TABLE hc_removals(
 id INTEGER PRIMARY KEY AUTOINCREMENT, hc_book_id INTEGER UNIQUE NOT NULL, user_book_id INTEGER,
 title TEXT NOT NULL, queued_at DATETIME NOT NULL, next_at DATETIME NOT NULL,
 attempts INTEGER NOT NULL DEFAULT 0, last_error TEXT
);
-- +goose StatementBegin
CREATE TRIGGER cancel_removal_link AFTER UPDATE OF hardcover_id ON books WHEN NEW.hardcover_id IS NOT NULL
BEGIN
 DELETE FROM hc_removals WHERE hc_book_id=NEW.hardcover_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER cancel_removal_insert AFTER INSERT ON books WHEN NEW.hardcover_id IS NOT NULL
BEGIN
 DELETE FROM hc_removals WHERE hc_book_id=NEW.hardcover_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER cancel_removal_insert;
DROP TRIGGER cancel_removal_link;
DROP TABLE hc_removals;
DROP TABLE removed_minutes;
DROP TABLE removed_reading;
