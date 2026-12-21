-- +goose Up
-- Existing links predate the sequence. Use the best recorded match timestamp,
-- with the stable library id as a deterministic tie breaker.
CREATE TABLE edition_links (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 book_id INTEGER UNIQUE NOT NULL REFERENCES books(id) ON DELETE CASCADE,
 hc_id INTEGER NOT NULL
);
CREATE INDEX edition_link_order ON edition_links(hc_id,seq);
INSERT INTO edition_links(book_id,hc_id)
 SELECT b.id,b.hardcover_id FROM books b LEFT JOIN hc_matches m ON b.id=m.book_id
 WHERE b.hardcover_id IS NOT NULL ORDER BY coalesce(m.updated_at,b.added_at),b.id;
CREATE VIEW secondary_editions AS
 SELECT l.book_id FROM edition_links l WHERE EXISTS
 (SELECT 1 FROM edition_links p WHERE p.hc_id=l.hc_id AND p.seq<l.seq);

-- +goose StatementBegin
CREATE TRIGGER edition_link_insert AFTER INSERT ON books WHEN NEW.hardcover_id IS NOT NULL
BEGIN
 INSERT INTO edition_links(book_id,hc_id) VALUES(NEW.id,NEW.hardcover_id);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER edition_link_update AFTER UPDATE OF hardcover_id ON books WHEN NEW.hardcover_id IS NOT OLD.hardcover_id
BEGIN
 DELETE FROM edition_links WHERE book_id=NEW.id;
 INSERT INTO edition_links(book_id,hc_id) SELECT NEW.id,NEW.hardcover_id WHERE NEW.hardcover_id IS NOT NULL;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER edition_promote AFTER DELETE ON edition_links
BEGIN
 DELETE FROM review_items WHERE kind='duplicate' AND reason='sameHardcoverBook'
 AND (book_id=OLD.book_id OR other_book_id=OLD.book_id);
 DELETE FROM edition_pairs WHERE reason='sameHardcoverBook' AND decided_at IS NULL
 AND (newer=OLD.book_id OR older=OLD.book_id);
 INSERT INTO hc_sync_queue(book_id,queued_at,next_at)
 SELECT book_id,current_timestamp,current_timestamp FROM edition_links WHERE hc_id=OLD.hc_id ORDER BY seq LIMIT 1
 ON CONFLICT(book_id) DO NOTHING;
END;
-- +goose StatementEnd

CREATE TABLE edition_skip(book_id INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE);
CREATE TABLE edition_pairs(
 newer INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
 older INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
 reason TEXT NOT NULL, decided_at DATETIME,
 PRIMARY KEY(newer,older), CHECK(newer>older)
);
CREATE INDEX edition_older ON edition_pairs(older);
INSERT INTO edition_pairs(newer,older,reason)
 SELECT book_id,other_book_id,reason FROM review_items WHERE kind='duplicate' AND book_id>other_book_id;

-- One indexed lookup per upload. Refresh only changed records before comparing.
CREATE TABLE edition_keys(
 book_id INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
 title TEXT NOT NULL, author TEXT NOT NULL,
 PRIMARY KEY(book_id,title,author)
);
CREATE INDEX edition_lookup ON edition_keys(title,author,book_id);
CREATE TABLE edition_dirty(book_id INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE);
INSERT INTO edition_dirty SELECT id FROM books;
-- +goose StatementBegin
CREATE TRIGGER dirty_edition_0 AFTER INSERT ON books
BEGIN
 INSERT INTO edition_dirty SELECT id FROM books WHERE id=NEW.id ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER dirty_edition_1 AFTER UPDATE OF title ON books
BEGIN
 INSERT INTO edition_dirty SELECT id FROM books WHERE id=NEW.id ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER dirty_edition_2 AFTER INSERT ON book_authors
BEGIN
 INSERT INTO edition_dirty SELECT id FROM books WHERE id=NEW.book_id ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER dirty_edition_3 AFTER DELETE ON book_authors
BEGIN
 INSERT INTO edition_dirty SELECT id FROM books WHERE id=OLD.book_id ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER dirty_edition_4 AFTER INSERT ON book_metadata
BEGIN
 INSERT INTO edition_dirty SELECT id FROM books WHERE id=NEW.book_id ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER dirty_edition_5 AFTER UPDATE OF file_values ON book_metadata
BEGIN
 INSERT INTO edition_dirty SELECT id FROM books WHERE id=NEW.book_id ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER dirty_edition_6 AFTER DELETE ON book_metadata
BEGIN
 INSERT INTO edition_dirty SELECT id FROM books WHERE id=OLD.book_id ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose Down
DROP TRIGGER dirty_edition_0;
DROP TRIGGER dirty_edition_1;
DROP TRIGGER dirty_edition_2;
DROP TRIGGER dirty_edition_3;
DROP TRIGGER dirty_edition_4;
DROP TRIGGER dirty_edition_5;
DROP TRIGGER dirty_edition_6;
DROP TRIGGER edition_link_update;
DROP TRIGGER edition_link_insert;
DROP TRIGGER edition_promote;
DROP VIEW secondary_editions;
DROP TABLE edition_dirty;
DROP TABLE edition_keys;
DROP TABLE edition_pairs;
DROP TABLE edition_skip;
DROP TABLE edition_links;
