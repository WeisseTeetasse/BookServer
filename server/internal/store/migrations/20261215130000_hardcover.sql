-- +goose Up
-- Hardcover cache. Everything here is a local copy of Hardcover data (or of
-- our matching against it), refreshed by background jobs so no request ever
-- waits on Hardcover. It can be dropped and rebuilt at any time; the only
-- link that lives on the library side is books.hardcover_id.

-- Books as Hardcover describes them (from lists, statuses, search, matches).
CREATE TABLE hc_books (
  id              INTEGER PRIMARY KEY,     -- Hardcover book id
  title           TEXT NOT NULL,
  subtitle        TEXT,
  slug            TEXT,
  authors         TEXT NOT NULL DEFAULT '[]', -- JSON array of names, in order
  series_name     TEXT,
  series_position REAL,
  release_year    INTEGER,
  pages           INTEGER,
  image_url       TEXT,
  description     TEXT,
  rating          REAL,                    -- Hardcover community average, 0..5
  users_count     INTEGER,
  isbns           TEXT NOT NULL DEFAULT '[]', -- JSON array, as far as known
  fetched_at      DATETIME NOT NULL
);

-- Lists the user owns (and, later, follows). The "Up next" widget picks one.
CREATE TABLE hc_lists (
  id          INTEGER PRIMARY KEY,         -- Hardcover list id
  name        TEXT NOT NULL,
  slug        TEXT,
  description TEXT,
  books_count INTEGER NOT NULL DEFAULT 0,
  ranked      INTEGER NOT NULL DEFAULT 0,  -- 1 = order matters
  own         INTEGER NOT NULL DEFAULT 1,  -- 1 = the user's own list
  position    INTEGER NOT NULL DEFAULT 0,  -- order as Hardcover shows them
  remote_updated_at DATETIME,
  fetched_at  DATETIME NOT NULL
);

CREATE TABLE hc_list_books (
  list_id    INTEGER NOT NULL REFERENCES hc_lists(id) ON DELETE CASCADE,
  hc_book_id INTEGER NOT NULL,
  position   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (list_id, hc_book_id)
);
CREATE INDEX hc_list_books_pos ON hc_list_books(list_id, position);

-- The user's reading status and rating per Hardcover book, as Hardcover has
-- them. Two-way sync (Phase 2) compares these with reading_states.
CREATE TABLE hc_user_books (
  hc_book_id        INTEGER PRIMARY KEY,
  user_book_id      INTEGER NOT NULL,      -- Hardcover user_books.id (needed for updates)
  status            TEXT NOT NULL CHECK (status IN ('want', 'reading', 'read', 'paused', 'dnf', 'ignored')),
  rating            REAL,
  progress          REAL,                  -- 0..1 of the latest read
  progress_pages    INTEGER,
  started_at        DATETIME,
  finished_at       DATETIME,
  date_added        DATETIME,
  remote_updated_at DATETIME,
  fetched_at        DATETIME NOT NULL
);
CREATE INDEX hc_user_books_status ON hc_user_books(status);

-- Matching of library books to Hardcover books.
--   auto      confident match, applied to books.hardcover_id
--   review    uncertain; waits for the one-at-a-time review
--   none      nothing plausible found
--   confirmed the user picked or confirmed the match
--   rejected  the user said none of the candidates is right
CREATE TABLE hc_matches (
  book_id    INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  state      TEXT NOT NULL CHECK (state IN ('auto', 'review', 'none', 'confirmed', 'rejected')),
  hc_book_id INTEGER,                      -- best candidate (or the chosen one)
  score      REAL NOT NULL DEFAULT 0,      -- 0..1 of the best candidate
  method     TEXT NOT NULL DEFAULT '',     -- isbn | search | manual
  candidates TEXT NOT NULL DEFAULT '[]',   -- JSON [{hcBookId, score, reasons}], best first
  updated_at DATETIME NOT NULL
);
CREATE INDEX hc_matches_state ON hc_matches(state);

-- Short-lived cache of interactive searches.
CREATE TABLE hc_search_cache (
  key        TEXT PRIMARY KEY,             -- normalised query + page
  hc_book_ids TEXT NOT NULL,               -- JSON array, in result order
  fetched_at DATETIME NOT NULL
);

-- +goose Down
DROP TABLE hc_search_cache;
DROP TABLE hc_matches;
DROP TABLE hc_user_books;
DROP TABLE hc_list_books;
DROP TABLE hc_lists;
DROP TABLE hc_books;
