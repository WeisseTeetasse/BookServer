-- +goose Up
-- Global search (feat/search): FTS5 indexes over the library's metadata,
-- kept up to date by triggers, so every way of changing a book (import,
-- Hardcover details, edits) is covered without the features knowing.
--
-- books_fts: one row per book, rowid = books.id. isbn holds digits only.
-- names_fts: authors, series and shelves; rowid = id * 4 + kind
--            (1 author, 2 series, 3 shelf).

CREATE VIEW book_search_doc AS
SELECT b.id,
       b.title,
       COALESCE(b.subtitle, '') AS subtitle,
       COALESCE((SELECT group_concat(name, ' · ') FROM (
           SELECT a.name FROM book_authors ba JOIN authors a ON a.id = ba.author_id
           WHERE ba.book_id = b.id ORDER BY ba.position)), '') AS authors,
       COALESCE((SELECT s.name FROM series s WHERE s.id = b.series_id), '') AS series,
       replace(replace(replace(COALESCE(b.isbn, ''), '-', ''), ' ', ''), 'x', 'X') AS isbn,
       COALESCE((SELECT group_concat(t.name, ' · ') FROM book_tags bt JOIN tags t ON t.id = bt.tag_id
                 WHERE bt.book_id = b.id), '') AS tags
FROM books b;

CREATE VIRTUAL TABLE books_fts USING fts5(
  title, subtitle, authors, series, isbn, tags,
  tokenize = 'unicode61 remove_diacritics 2',
  prefix = '2 3'
);

CREATE VIRTUAL TABLE names_fts USING fts5(
  name,
  tokenize = 'unicode61 remove_diacritics 2',
  prefix = '2 3'
);

INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
  SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc;
INSERT INTO names_fts(rowid, name) SELECT id * 4 + 1, name FROM authors;
INSERT INTO names_fts(rowid, name) SELECT id * 4 + 2, name FROM series;
INSERT INTO names_fts(rowid, name) SELECT id * 4 + 3, name FROM shelves;

-- +goose StatementBegin
CREATE TRIGGER search_books_ins AFTER INSERT ON books BEGIN
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_books_upd AFTER UPDATE OF title, subtitle, isbn, series_id ON books BEGIN
  DELETE FROM books_fts WHERE rowid = NEW.id;
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_books_del AFTER DELETE ON books BEGIN
  DELETE FROM books_fts WHERE rowid = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_book_authors_ins AFTER INSERT ON book_authors BEGIN
  DELETE FROM books_fts WHERE rowid = NEW.book_id;
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = NEW.book_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_book_authors_del AFTER DELETE ON book_authors BEGIN
  DELETE FROM books_fts WHERE rowid = OLD.book_id;
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = OLD.book_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_book_tags_ins AFTER INSERT ON book_tags BEGIN
  DELETE FROM books_fts WHERE rowid = NEW.book_id;
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = NEW.book_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_book_tags_del AFTER DELETE ON book_tags BEGIN
  DELETE FROM books_fts WHERE rowid = OLD.book_id;
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = OLD.book_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_authors_ins AFTER INSERT ON authors BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 1, NEW.name);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_authors_upd AFTER UPDATE OF name ON authors BEGIN
  DELETE FROM names_fts WHERE rowid = NEW.id * 4 + 1;
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 1, NEW.name);
  DELETE FROM books_fts WHERE rowid IN (SELECT book_id FROM book_authors WHERE author_id = NEW.id);
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc
    WHERE id IN (SELECT book_id FROM book_authors WHERE author_id = NEW.id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_authors_del AFTER DELETE ON authors BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_series_ins AFTER INSERT ON series BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 2, NEW.name);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_series_upd AFTER UPDATE OF name ON series BEGIN
  DELETE FROM names_fts WHERE rowid = NEW.id * 4 + 2;
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 2, NEW.name);
  DELETE FROM books_fts WHERE rowid IN (SELECT id FROM books WHERE series_id = NEW.id);
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc
    WHERE id IN (SELECT id FROM books WHERE series_id = NEW.id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_series_del AFTER DELETE ON series BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 2;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_tags_upd AFTER UPDATE OF name ON tags BEGIN
  DELETE FROM books_fts WHERE rowid IN (SELECT book_id FROM book_tags WHERE tag_id = NEW.id);
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc
    WHERE id IN (SELECT book_id FROM book_tags WHERE tag_id = NEW.id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_shelves_ins AFTER INSERT ON shelves BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 3, NEW.name);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_shelves_upd AFTER UPDATE OF name ON shelves BEGIN
  DELETE FROM names_fts WHERE rowid = NEW.id * 4 + 3;
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 3, NEW.name);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER search_shelves_del AFTER DELETE ON shelves BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 3;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER search_shelves_del;
DROP TRIGGER search_shelves_upd;
DROP TRIGGER search_shelves_ins;
DROP TRIGGER search_tags_upd;
DROP TRIGGER search_series_del;
DROP TRIGGER search_series_upd;
DROP TRIGGER search_series_ins;
DROP TRIGGER search_authors_del;
DROP TRIGGER search_authors_upd;
DROP TRIGGER search_authors_ins;
DROP TRIGGER search_book_tags_del;
DROP TRIGGER search_book_tags_ins;
DROP TRIGGER search_book_authors_del;
DROP TRIGGER search_book_authors_ins;
DROP TRIGGER search_books_del;
DROP TRIGGER search_books_upd;
DROP TRIGGER search_books_ins;
DROP TABLE names_fts;
DROP TABLE books_fts;
DROP VIEW book_search_doc;
