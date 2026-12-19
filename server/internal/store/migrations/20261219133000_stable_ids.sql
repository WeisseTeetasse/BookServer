-- +goose NO TRANSACTION
-- +goose Up
-- Stable ids (pass-2 review BS-16, BS-17, BS-18, BS-36; owner's decision of
-- 19 Dec 2026). Without AUTOINCREMENT SQLite hands the highest deleted id to
-- the next new row, so a stale action (a late review decision, a delayed
-- DELETE /books/{id}, a smart shelf on a removed shelf or author) hit an
-- unrelated new row. Every table whose ids the API hands out and whose rows
-- can be deleted is rebuilt with AUTOINCREMENT: ids are never used twice.
--
-- books.cover_serial remembers the highest cover version a book ever had, so
-- a cover added after a removal gets a new version (and a new immutable URL)
-- instead of starting at 1 again (BS-36).
--
-- Rebuilding a parent table needs foreign keys off (DROP TABLE would
-- otherwise cascade) and legacy ALTER TABLE (a modern RENAME re-checks every
-- view and trigger while the table is half replaced). Both are connection
-- settings, so this migration runs outside goose's transaction; the store's
-- writer pool has exactly one connection. Ids are copied unchanged, so every
-- foreign key, FTS rowid and names_fts rowid stays valid.
PRAGMA foreign_keys = OFF;
PRAGMA legacy_alter_table = ON;
BEGIN IMMEDIATE;

-- series
CREATE TABLE series__rebuild (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  name         TEXT NOT NULL COLLATE NOCASE UNIQUE,
  sort_name    TEXT NOT NULL,
  hardcover_id INTEGER
);
INSERT INTO series__rebuild (id, name, sort_name, hardcover_id)
  SELECT id, name, sort_name, hardcover_id FROM series;
DROP TABLE series;
ALTER TABLE series__rebuild RENAME TO series;
-- +goose StatementBegin
CREATE TRIGGER search_series_ins AFTER INSERT ON series BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 2, NEW.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_series_del AFTER DELETE ON series BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 2;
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

-- authors
CREATE TABLE authors__rebuild (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  name         TEXT NOT NULL COLLATE NOCASE UNIQUE,
  sort_name    TEXT NOT NULL,              -- "Le Guin, Ursula K."
  hardcover_id INTEGER
);
INSERT INTO authors__rebuild (id, name, sort_name, hardcover_id)
  SELECT id, name, sort_name, hardcover_id FROM authors;
DROP TABLE authors;
ALTER TABLE authors__rebuild RENAME TO authors;
-- +goose StatementBegin
CREATE TRIGGER search_authors_ins AFTER INSERT ON authors BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 1, NEW.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_authors_del AFTER DELETE ON authors BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 1;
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

-- books
CREATE TABLE books__rebuild (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  uuid           TEXT NOT NULL UNIQUE,     -- stable id for Kobo sync and file names
  title          TEXT NOT NULL,
  sort_title     TEXT NOT NULL,            -- "Left Hand of Darkness, The"
  subtitle       TEXT,
  description    TEXT,
  language       TEXT,
  publisher      TEXT,
  published_date TEXT,                     -- YYYY, YYYY-MM or YYYY-MM-DD
  isbn           TEXT,
  page_count     INTEGER,
  hardcover_id   INTEGER,
  series_id      INTEGER REFERENCES series(id) ON DELETE SET NULL,
  series_index   REAL,
  cover_version  INTEGER NOT NULL DEFAULT 0, -- 0 = no cover; bumped on change (cache busting)
  cover_color    TEXT,                     -- #rrggbb
  added_at       DATETIME NOT NULL,
  updated_at     DATETIME NOT NULL,
  cover_serial   INTEGER NOT NULL DEFAULT 0 -- highest cover_version ever used (never reset)
);
INSERT INTO books__rebuild (id, uuid, title, sort_title, subtitle, description, language, publisher, published_date, isbn, page_count, hardcover_id, series_id, series_index, cover_version, cover_color, added_at, updated_at, cover_serial)
  SELECT b.id, b.uuid, b.title, b.sort_title, b.subtitle, b.description, b.language, b.publisher, b.published_date, b.isbn, b.page_count, b.hardcover_id, b.series_id, b.series_index, b.cover_version, b.cover_color, b.added_at, b.updated_at,
         MAX(b.cover_version, COALESCE(p.cover_version, 0))
  FROM books b LEFT JOIN cover_palettes p ON p.book_id = b.id;
DROP TABLE books;
ALTER TABLE books__rebuild RENAME TO books;
CREATE INDEX books_added_at   ON books(added_at);
CREATE INDEX books_sort_title ON books(sort_title);
CREATE INDEX books_series     ON books(series_id, series_index);
CREATE INDEX books_isbn       ON books(isbn);
CREATE INDEX books_hardcover  ON books(hardcover_id);
-- +goose StatementBegin
CREATE TRIGGER search_books_ins AFTER INSERT ON books BEGIN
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
CREATE TRIGGER search_books_upd AFTER UPDATE OF title, subtitle, isbn, series_id ON books BEGIN
  DELETE FROM books_fts WHERE rowid = NEW.id;
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = NEW.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER books_sync_link AFTER UPDATE OF hardcover_id ON books
WHEN NEW.hardcover_id IS NOT NULL AND OLD.hardcover_id IS NOT NEW.hardcover_id
BEGIN
  INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
    VALUES (NEW.id, strftime('%Y-%m-%d %H:%M:%f', 'now'), strftime('%Y-%m-%d %H:%M:%f', 'now'))
    ON CONFLICT (book_id) DO NOTHING;
END;
-- +goose StatementEnd

-- review_items
CREATE TABLE review_items__rebuild (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  kind          TEXT NOT NULL,             -- duplicate | hardcover.match | ...
  book_id       INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  other_book_id INTEGER REFERENCES books(id) ON DELETE CASCADE, -- duplicate: the book already there
  reason        TEXT NOT NULL DEFAULT '',  -- duplicate: sameIsbn | sameTitleAuthor
  created_at    DATETIME NOT NULL,
  UNIQUE (kind, book_id)
);
INSERT INTO review_items__rebuild (id, kind, book_id, other_book_id, reason, created_at)
  SELECT id, kind, book_id, other_book_id, reason, created_at FROM review_items;
DROP TABLE review_items;
ALTER TABLE review_items__rebuild RENAME TO review_items;
CREATE INDEX review_items_created ON review_items(created_at, id);
CREATE INDEX review_items_other ON review_items(other_book_id);

-- shelves
CREATE TABLE shelves__rebuild (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  name              TEXT NOT NULL,
  kind              TEXT NOT NULL CHECK (kind IN ('manual', 'smart')),
  filter            TEXT,                  -- JSON, smart shelves only
  position          INTEGER NOT NULL DEFAULT 0,
  created_at        DATETIME NOT NULL,
  updated_at        DATETIME NOT NULL,
  description       TEXT,
  sort              TEXT,                  -- shelf | added | title | author | series | published
  sort_order        TEXT,                  -- asc | desc
  hardcover_list_id INTEGER
);
INSERT INTO shelves__rebuild (id, name, kind, filter, position, created_at, updated_at, description, sort, sort_order, hardcover_list_id)
  SELECT id, name, kind, filter, position, created_at, updated_at, description, sort, sort_order, hardcover_list_id FROM shelves;
DROP TABLE shelves;
ALTER TABLE shelves__rebuild RENAME TO shelves;
CREATE INDEX shelves_position ON shelves(position);
-- +goose StatementBegin
CREATE TRIGGER search_shelves_ins AFTER INSERT ON shelves BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 3, NEW.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_shelves_del AFTER DELETE ON shelves BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 3;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_shelves_upd AFTER UPDATE OF name ON shelves BEGIN
  DELETE FROM names_fts WHERE rowid = NEW.id * 4 + 3;
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 3, NEW.name);
END;
-- +goose StatementEnd

-- kobo_devices
CREATE TABLE kobo_devices__rebuild (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  token          TEXT NOT NULL UNIQUE,
  name           TEXT NOT NULL,
  only_shelves   TEXT,             -- JSON array of shelf ids; NULL = every book
  user_agent     TEXT,             -- as last seen
  created_at     DATETIME NOT NULL,
  last_sync_at   DATETIME,
  kobo_device_id TEXT,             -- the Kobo's own device id (x-kobo-deviceid)
  sync_issued    INTEGER NOT NULL DEFAULT 0, -- last receipt given out
  sync_confirmed INTEGER           -- last receipt the Kobo came back with; NULL = none
);
INSERT INTO kobo_devices__rebuild (id, token, name, only_shelves, user_agent, created_at, last_sync_at, kobo_device_id, sync_issued, sync_confirmed)
  SELECT id, token, name, only_shelves, user_agent, created_at, last_sync_at, kobo_device_id, sync_issued, sync_confirmed FROM kobo_devices;
DROP TABLE kobo_devices;
ALTER TABLE kobo_devices__rebuild RENAME TO kobo_devices;
-- +goose StatementBegin
CREATE TRIGGER kobo_minutes_device_delete AFTER DELETE ON kobo_devices
BEGIN
  DELETE FROM kobo_device_minutes WHERE device_key = OLD.id;
END;
-- +goose StatementEnd

-- annotations
CREATE TABLE annotations__rebuild (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  kobo_id          TEXT NOT NULL UNIQUE,   -- the Kobo's annotation id (uuid)
  book_id          INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  device_id        INTEGER REFERENCES kobo_devices(id) ON DELETE SET NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('highlight', 'note', 'bookmark')),
  text             TEXT NOT NULL DEFAULT '', -- the highlighted words
  note             TEXT,                     -- what was typed on the Kobo
  color            TEXT,                     -- colour Kobos only
  chapter_title    TEXT,
  chapter_file     TEXT,
  chapter_progress REAL,
  position         REAL,                     -- 0..1 through the whole book
  page_label       TEXT,                     -- printed page ("xii", "123") or estimate ("123")
  page_source      TEXT CHECK (page_source IN ('print', 'estimate')),
  starred          INTEGER NOT NULL DEFAULT 0,
  kobo_json        TEXT NOT NULL,
  kobo_modified_at DATETIME NOT NULL,        -- clientLastModifiedUtc
  created_at       DATETIME NOT NULL,        -- first seen here (or created on the Kobo, from an import)
  updated_at       DATETIME NOT NULL,
  deleted_at       DATETIME,                 -- trash: deleted on the Kobo ('kobo') or here ('user')
  deleted_by       TEXT CHECK (deleted_by IN ('kobo', 'user')),
  purged           INTEGER NOT NULL DEFAULT 0, -- out of the trash for good (user deletions only)
  hc_journal_id    INTEGER,                  -- Hardcover reading journal entry (quote)
  hc_hash          TEXT,                     -- what was last sent to Hardcover
  hc_choice        TEXT CHECK (hc_choice IN ('send', 'skip')),
  hc_sent_at       DATETIME,                 -- when the quote was added
  hc_book_id       INTEGER
);
INSERT INTO annotations__rebuild (id, kobo_id, book_id, device_id, kind, text, note, color, chapter_title, chapter_file, chapter_progress, position, page_label, page_source, starred, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at, deleted_by, purged, hc_journal_id, hc_hash, hc_choice, hc_sent_at, hc_book_id)
  SELECT id, kobo_id, book_id, device_id, kind, text, note, color, chapter_title, chapter_file, chapter_progress, position, page_label, page_source, starred, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at, deleted_by, purged, hc_journal_id, hc_hash, hc_choice, hc_sent_at, hc_book_id FROM annotations;
DROP TABLE annotations;
ALTER TABLE annotations__rebuild RENAME TO annotations;
CREATE INDEX annotations_book ON annotations(book_id, position);
CREATE INDEX annotations_recent ON annotations(created_at);

-- jobs
CREATE TABLE jobs__rebuild (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  kind        TEXT NOT NULL,
  title       TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'queued'
              CHECK (status IN ('queued', 'running', 'done', 'failed', 'canceled')),
  params      TEXT NOT NULL DEFAULT '{}',  -- JSON
  result      TEXT,                        -- JSON
  error       TEXT,
  progress    REAL NOT NULL DEFAULT 0,
  message     TEXT NOT NULL DEFAULT '',
  created_at  DATETIME NOT NULL,
  started_at  DATETIME,
  finished_at DATETIME
);
INSERT INTO jobs__rebuild (id, kind, title, status, params, result, error, progress, message, created_at, started_at, finished_at)
  SELECT id, kind, title, status, params, result, error, progress, message, created_at, started_at, finished_at FROM jobs;
DROP TABLE jobs;
ALTER TABLE jobs__rebuild RENAME TO jobs;
CREATE INDEX jobs_status ON jobs(status, id);

-- Start every sequence above the highest id in use or still referred to.
DELETE FROM sqlite_sequence WHERE name IN ('series', 'authors', 'books', 'review_items', 'shelves', 'kobo_devices', 'annotations', 'jobs');
INSERT INTO sqlite_sequence (name, seq) SELECT 'series', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM series
  UNION ALL SELECT MAX(CAST(json_extract(filter, '$.seriesId') AS INTEGER)) AS v FROM shelves WHERE json_valid(filter));
INSERT INTO sqlite_sequence (name, seq) SELECT 'authors', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM authors
  UNION ALL SELECT MAX(CAST(json_extract(filter, '$.authorId') AS INTEGER)) AS v FROM shelves WHERE json_valid(filter));
INSERT INTO sqlite_sequence (name, seq) SELECT 'books', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM books
  UNION ALL SELECT MAX(book_id) AS v FROM log_entries
  UNION ALL SELECT MAX(book_id) AS v FROM hc_sync_log
  UNION ALL SELECT MAX(book_id) AS v FROM reading_log);
INSERT INTO sqlite_sequence (name, seq) SELECT 'review_items', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM review_items);
INSERT INTO sqlite_sequence (name, seq) SELECT 'shelves', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM shelves
  UNION ALL SELECT MAX(CAST(json_extract(filter, '$.shelfId') AS INTEGER)) AS v FROM shelves WHERE json_valid(filter));
INSERT INTO sqlite_sequence (name, seq) SELECT 'kobo_devices', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM kobo_devices);
INSERT INTO sqlite_sequence (name, seq) SELECT 'annotations', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM annotations);
INSERT INTO sqlite_sequence (name, seq) SELECT 'jobs', COALESCE(MAX(v), 0) FROM (
  SELECT MAX(id) AS v FROM jobs
  UNION ALL SELECT MAX(job_id) AS v FROM log_entries);
COMMIT;
PRAGMA legacy_alter_table = OFF;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
PRAGMA legacy_alter_table = ON;
BEGIN IMMEDIATE;

-- series
CREATE TABLE series__rebuild (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL COLLATE NOCASE UNIQUE,
  sort_name    TEXT NOT NULL,
  hardcover_id INTEGER
);
INSERT INTO series__rebuild (id, name, sort_name, hardcover_id)
  SELECT id, name, sort_name, hardcover_id FROM series;
DROP TABLE series;
ALTER TABLE series__rebuild RENAME TO series;
-- +goose StatementBegin
CREATE TRIGGER search_series_ins AFTER INSERT ON series BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 2, NEW.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_series_del AFTER DELETE ON series BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 2;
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

-- authors
CREATE TABLE authors__rebuild (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL COLLATE NOCASE UNIQUE,
  sort_name    TEXT NOT NULL,              -- "Le Guin, Ursula K."
  hardcover_id INTEGER
);
INSERT INTO authors__rebuild (id, name, sort_name, hardcover_id)
  SELECT id, name, sort_name, hardcover_id FROM authors;
DROP TABLE authors;
ALTER TABLE authors__rebuild RENAME TO authors;
-- +goose StatementBegin
CREATE TRIGGER search_authors_ins AFTER INSERT ON authors BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 1, NEW.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_authors_del AFTER DELETE ON authors BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 1;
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

-- books
CREATE TABLE books__rebuild (
  id             INTEGER PRIMARY KEY,
  uuid           TEXT NOT NULL UNIQUE,     -- stable id for Kobo sync and file names
  title          TEXT NOT NULL,
  sort_title     TEXT NOT NULL,            -- "Left Hand of Darkness, The"
  subtitle       TEXT,
  description    TEXT,
  language       TEXT,
  publisher      TEXT,
  published_date TEXT,                     -- YYYY, YYYY-MM or YYYY-MM-DD
  isbn           TEXT,
  page_count     INTEGER,
  hardcover_id   INTEGER,
  series_id      INTEGER REFERENCES series(id) ON DELETE SET NULL,
  series_index   REAL,
  cover_version  INTEGER NOT NULL DEFAULT 0, -- 0 = no cover; bumped on change (cache busting)
  cover_color    TEXT,                     -- #rrggbb
  added_at       DATETIME NOT NULL,
  updated_at     DATETIME NOT NULL
);
INSERT INTO books__rebuild (id, uuid, title, sort_title, subtitle, description, language, publisher, published_date, isbn, page_count, hardcover_id, series_id, series_index, cover_version, cover_color, added_at, updated_at)
  SELECT id, uuid, title, sort_title, subtitle, description, language, publisher, published_date, isbn, page_count, hardcover_id, series_id, series_index, cover_version, cover_color, added_at, updated_at FROM books;
DROP TABLE books;
ALTER TABLE books__rebuild RENAME TO books;
CREATE INDEX books_added_at   ON books(added_at);
CREATE INDEX books_sort_title ON books(sort_title);
CREATE INDEX books_series     ON books(series_id, series_index);
CREATE INDEX books_isbn       ON books(isbn);
CREATE INDEX books_hardcover  ON books(hardcover_id);
-- +goose StatementBegin
CREATE TRIGGER search_books_ins AFTER INSERT ON books BEGIN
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
CREATE TRIGGER search_books_upd AFTER UPDATE OF title, subtitle, isbn, series_id ON books BEGIN
  DELETE FROM books_fts WHERE rowid = NEW.id;
  INSERT INTO books_fts(rowid, title, subtitle, authors, series, isbn, tags)
    SELECT id, title, subtitle, authors, series, isbn, tags FROM book_search_doc WHERE id = NEW.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER books_sync_link AFTER UPDATE OF hardcover_id ON books
WHEN NEW.hardcover_id IS NOT NULL AND OLD.hardcover_id IS NOT NEW.hardcover_id
BEGIN
  INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
    VALUES (NEW.id, strftime('%Y-%m-%d %H:%M:%f', 'now'), strftime('%Y-%m-%d %H:%M:%f', 'now'))
    ON CONFLICT (book_id) DO NOTHING;
END;
-- +goose StatementEnd

-- review_items
CREATE TABLE review_items__rebuild (
  id            INTEGER PRIMARY KEY,
  kind          TEXT NOT NULL,             -- duplicate | hardcover.match | ...
  book_id       INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  other_book_id INTEGER REFERENCES books(id) ON DELETE CASCADE, -- duplicate: the book already there
  reason        TEXT NOT NULL DEFAULT '',  -- duplicate: sameIsbn | sameTitleAuthor
  created_at    DATETIME NOT NULL,
  UNIQUE (kind, book_id)
);
INSERT INTO review_items__rebuild (id, kind, book_id, other_book_id, reason, created_at)
  SELECT id, kind, book_id, other_book_id, reason, created_at FROM review_items;
DROP TABLE review_items;
ALTER TABLE review_items__rebuild RENAME TO review_items;
CREATE INDEX review_items_created ON review_items(created_at, id);
CREATE INDEX review_items_other ON review_items(other_book_id);

-- shelves
CREATE TABLE shelves__rebuild (
  id                INTEGER PRIMARY KEY,
  name              TEXT NOT NULL,
  kind              TEXT NOT NULL CHECK (kind IN ('manual', 'smart')),
  filter            TEXT,                  -- JSON, smart shelves only
  position          INTEGER NOT NULL DEFAULT 0,
  created_at        DATETIME NOT NULL,
  updated_at        DATETIME NOT NULL,
  description       TEXT,
  sort              TEXT,                  -- shelf | added | title | author | series | published
  sort_order        TEXT,                  -- asc | desc
  hardcover_list_id INTEGER
);
INSERT INTO shelves__rebuild (id, name, kind, filter, position, created_at, updated_at, description, sort, sort_order, hardcover_list_id)
  SELECT id, name, kind, filter, position, created_at, updated_at, description, sort, sort_order, hardcover_list_id FROM shelves;
DROP TABLE shelves;
ALTER TABLE shelves__rebuild RENAME TO shelves;
CREATE INDEX shelves_position ON shelves(position);
-- +goose StatementBegin
CREATE TRIGGER search_shelves_ins AFTER INSERT ON shelves BEGIN
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 3, NEW.name);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_shelves_del AFTER DELETE ON shelves BEGIN
  DELETE FROM names_fts WHERE rowid = OLD.id * 4 + 3;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER search_shelves_upd AFTER UPDATE OF name ON shelves BEGIN
  DELETE FROM names_fts WHERE rowid = NEW.id * 4 + 3;
  INSERT INTO names_fts(rowid, name) VALUES (NEW.id * 4 + 3, NEW.name);
END;
-- +goose StatementEnd

-- kobo_devices
CREATE TABLE kobo_devices__rebuild (
  id             INTEGER PRIMARY KEY,
  token          TEXT NOT NULL UNIQUE,
  name           TEXT NOT NULL,
  only_shelves   TEXT,             -- JSON array of shelf ids; NULL = every book
  user_agent     TEXT,             -- as last seen
  created_at     DATETIME NOT NULL,
  last_sync_at   DATETIME,
  kobo_device_id TEXT,             -- the Kobo's own device id (x-kobo-deviceid)
  sync_issued    INTEGER NOT NULL DEFAULT 0, -- last receipt given out
  sync_confirmed INTEGER           -- last receipt the Kobo came back with; NULL = none
);
INSERT INTO kobo_devices__rebuild (id, token, name, only_shelves, user_agent, created_at, last_sync_at, kobo_device_id, sync_issued, sync_confirmed)
  SELECT id, token, name, only_shelves, user_agent, created_at, last_sync_at, kobo_device_id, sync_issued, sync_confirmed FROM kobo_devices;
DROP TABLE kobo_devices;
ALTER TABLE kobo_devices__rebuild RENAME TO kobo_devices;
-- +goose StatementBegin
CREATE TRIGGER kobo_minutes_device_delete AFTER DELETE ON kobo_devices
BEGIN
  DELETE FROM kobo_device_minutes WHERE device_key = OLD.id;
END;
-- +goose StatementEnd

-- annotations
CREATE TABLE annotations__rebuild (
  id               INTEGER PRIMARY KEY,
  kobo_id          TEXT NOT NULL UNIQUE,   -- the Kobo's annotation id (uuid)
  book_id          INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  device_id        INTEGER REFERENCES kobo_devices(id) ON DELETE SET NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('highlight', 'note', 'bookmark')),
  text             TEXT NOT NULL DEFAULT '', -- the highlighted words
  note             TEXT,                     -- what was typed on the Kobo
  color            TEXT,                     -- colour Kobos only
  chapter_title    TEXT,
  chapter_file     TEXT,
  chapter_progress REAL,
  position         REAL,                     -- 0..1 through the whole book
  page_label       TEXT,                     -- printed page ("xii", "123") or estimate ("123")
  page_source      TEXT CHECK (page_source IN ('print', 'estimate')),
  starred          INTEGER NOT NULL DEFAULT 0,
  kobo_json        TEXT NOT NULL,
  kobo_modified_at DATETIME NOT NULL,        -- clientLastModifiedUtc
  created_at       DATETIME NOT NULL,        -- first seen here (or created on the Kobo, from an import)
  updated_at       DATETIME NOT NULL,
  deleted_at       DATETIME,                 -- trash: deleted on the Kobo ('kobo') or here ('user')
  deleted_by       TEXT CHECK (deleted_by IN ('kobo', 'user')),
  purged           INTEGER NOT NULL DEFAULT 0, -- out of the trash for good (user deletions only)
  hc_journal_id    INTEGER,                  -- Hardcover reading journal entry (quote)
  hc_hash          TEXT,                     -- what was last sent to Hardcover
  hc_choice        TEXT CHECK (hc_choice IN ('send', 'skip')),
  hc_sent_at       DATETIME,                 -- when the quote was added
  hc_book_id       INTEGER
);
INSERT INTO annotations__rebuild (id, kobo_id, book_id, device_id, kind, text, note, color, chapter_title, chapter_file, chapter_progress, position, page_label, page_source, starred, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at, deleted_by, purged, hc_journal_id, hc_hash, hc_choice, hc_sent_at, hc_book_id)
  SELECT id, kobo_id, book_id, device_id, kind, text, note, color, chapter_title, chapter_file, chapter_progress, position, page_label, page_source, starred, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at, deleted_by, purged, hc_journal_id, hc_hash, hc_choice, hc_sent_at, hc_book_id FROM annotations;
DROP TABLE annotations;
ALTER TABLE annotations__rebuild RENAME TO annotations;
CREATE INDEX annotations_book ON annotations(book_id, position);
CREATE INDEX annotations_recent ON annotations(created_at);

-- jobs
CREATE TABLE jobs__rebuild (
  id          INTEGER PRIMARY KEY,
  kind        TEXT NOT NULL,
  title       TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'queued'
              CHECK (status IN ('queued', 'running', 'done', 'failed', 'canceled')),
  params      TEXT NOT NULL DEFAULT '{}',  -- JSON
  result      TEXT,                        -- JSON
  error       TEXT,
  progress    REAL NOT NULL DEFAULT 0,
  message     TEXT NOT NULL DEFAULT '',
  created_at  DATETIME NOT NULL,
  started_at  DATETIME,
  finished_at DATETIME
);
INSERT INTO jobs__rebuild (id, kind, title, status, params, result, error, progress, message, created_at, started_at, finished_at)
  SELECT id, kind, title, status, params, result, error, progress, message, created_at, started_at, finished_at FROM jobs;
DROP TABLE jobs;
ALTER TABLE jobs__rebuild RENAME TO jobs;
CREATE INDEX jobs_status ON jobs(status, id);

DELETE FROM sqlite_sequence WHERE name IN ('series', 'authors', 'books', 'review_items', 'shelves', 'kobo_devices', 'annotations', 'jobs');
COMMIT;
PRAGMA legacy_alter_table = OFF;
PRAGMA foreign_keys = ON;

