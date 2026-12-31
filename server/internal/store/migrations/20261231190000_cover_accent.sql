-- +goose Up
-- The cover's strongest colour, dark enough to read on light paper
-- (palette.Accent), as "#rrggbb"; '' for an unreadable cover. NULL: not
-- worked out yet, which the palette worker does at the next start.
ALTER TABLE cover_palettes ADD COLUMN accent TEXT;

-- +goose Down
ALTER TABLE cover_palettes DROP COLUMN accent;
