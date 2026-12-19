-- +goose Up
-- Generation of what the Hardcover twin search reads (pass-3 review, point
-- 4). The twin cache (hardcover/duplicates.go) used to compare row counts
-- and max(fetched_at), which misses a change written with an older timestamp
-- (a clock set back, as on a Raspberry Pi without a clock battery before it
-- reaches a time server). These triggers count every change to the inputs
-- instead: the shelf (which books, which status) and each book's title,
-- subtitle and authors. They run in the writing transaction, so a rolled
-- back write leaves the generation as it was. Writes that change only
-- other columns (fetched_at, ratings, progress) keep it.
-- A migration that rebuilds hc_books or hc_user_books must create these
-- triggers again.
CREATE TABLE twin_generation (
  id         INTEGER PRIMARY KEY CHECK (id = 1),
  generation INTEGER NOT NULL
);
INSERT INTO twin_generation (id, generation) VALUES (1, 0);

-- +goose StatementBegin
CREATE TRIGGER twin_hc_books_insert AFTER INSERT ON hc_books
BEGIN
  UPDATE twin_generation SET generation = generation + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER twin_hc_books_delete AFTER DELETE ON hc_books
BEGIN
  UPDATE twin_generation SET generation = generation + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER twin_hc_books_update AFTER UPDATE ON hc_books
WHEN OLD.id IS NOT NEW.id OR OLD.title IS NOT NEW.title OR OLD.subtitle IS NOT NEW.subtitle OR OLD.authors IS NOT NEW.authors
BEGIN
  UPDATE twin_generation SET generation = generation + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER twin_hc_user_books_insert AFTER INSERT ON hc_user_books
BEGIN
  UPDATE twin_generation SET generation = generation + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER twin_hc_user_books_delete AFTER DELETE ON hc_user_books
BEGIN
  UPDATE twin_generation SET generation = generation + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER twin_hc_user_books_update AFTER UPDATE ON hc_user_books
WHEN OLD.hc_book_id IS NOT NEW.hc_book_id OR OLD.status IS NOT NEW.status
BEGIN
  UPDATE twin_generation SET generation = generation + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER twin_hc_books_insert;
DROP TRIGGER twin_hc_books_delete;
DROP TRIGGER twin_hc_books_update;
DROP TRIGGER twin_hc_user_books_insert;
DROP TRIGGER twin_hc_user_books_delete;
DROP TRIGGER twin_hc_user_books_update;
DROP TABLE twin_generation;
