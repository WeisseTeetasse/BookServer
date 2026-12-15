-- +goose Up
-- Main colours of each book's cover (see internal/palette). A row belongs to
-- one cover_version; when the cover changes it is recomputed.
CREATE TABLE cover_palettes (
  book_id       INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  cover_version INTEGER NOT NULL,
  colors        TEXT NOT NULL            -- JSON array of "#rrggbb", most prominent first
);

-- +goose Down
DROP TABLE cover_palettes;
