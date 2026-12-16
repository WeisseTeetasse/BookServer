-- +goose Up
-- Shelves (feat/shelves): a description, the shelf view's own sort, and room
-- for mirroring a Hardcover list later (not used yet).
ALTER TABLE shelves ADD COLUMN description TEXT;
ALTER TABLE shelves ADD COLUMN sort TEXT;        -- shelf | added | title | author | series | published
ALTER TABLE shelves ADD COLUMN sort_order TEXT;  -- asc | desc
ALTER TABLE shelves ADD COLUMN hardcover_list_id INTEGER;
CREATE INDEX shelves_position ON shelves(position);
CREATE INDEX shelf_books_order ON shelf_books(shelf_id, position);

-- +goose Down
DROP INDEX shelf_books_order;
DROP INDEX shelves_position;
ALTER TABLE shelves DROP COLUMN hardcover_list_id;
ALTER TABLE shelves DROP COLUMN sort_order;
ALTER TABLE shelves DROP COLUMN sort;
ALTER TABLE shelves DROP COLUMN description;
