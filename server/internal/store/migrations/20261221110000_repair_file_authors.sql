-- +goose Up
-- "Keep the new edition" stored the file's author list as a JSON string
-- ("[\"A\"]") instead of an array, so the Hardcover details job failed on
-- those books (HC-240) and they kept showing the file's own details. Turn
-- such strings back into arrays; the details job picks the books up again
-- at the next start (BooksNeedingMetadata).
UPDATE book_metadata
SET file_values = json_set(file_values, '$.authors', json(json_extract(file_values, '$.authors')))
WHERE json_valid(file_values)
  AND json_type(file_values, '$.authors') = 'text'
  AND json_valid(json_extract(file_values, '$.authors'))
  AND json_type(json_extract(file_values, '$.authors')) = 'array';

-- +goose Down
SELECT 1;
