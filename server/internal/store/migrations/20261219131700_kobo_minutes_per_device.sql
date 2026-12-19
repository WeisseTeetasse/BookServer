-- +goose Up
-- Kobo reading minutes are counted per Kobo (BS-30). SpentReadingMinutes is
-- each Kobo's own running total for a book, but kobo_reading keeps only the
-- latest report of any Kobo. With two Kobos the difference between one
-- Kobo's total and the other's was logged as reading done (100 on one, 20 on
-- the other, back to 105 on the first: 85 minutes). Each Kobo's last total
-- now lives here, and a step is the difference to that Kobo's own last one.
-- The counting is done in kobo/reading.go (logMinutes), not by a trigger: a
-- trigger on kobo_reading cannot tell a total the Kobo reported from one
-- that was only kept from another Kobo's report.
CREATE TABLE kobo_device_minutes (
  book_id       INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  device_key    INTEGER NOT NULL,  -- kobo_devices.id; 0: no device known
  spent_minutes INTEGER NOT NULL,
  PRIMARY KEY (book_id, device_key)
);

-- What every book's last Kobo reported so far.
INSERT INTO kobo_device_minutes (book_id, device_key, spent_minutes)
SELECT book_id, COALESCE(device_id, 0), spent_minutes FROM kobo_reading WHERE spent_minutes IS NOT NULL;

DROP TRIGGER reading_log_kobo_minutes;

-- A removed Kobo's totals go with it: a new Kobo may get its id again.
-- +goose StatementBegin
CREATE TRIGGER kobo_minutes_device_delete AFTER DELETE ON kobo_devices
BEGIN
  DELETE FROM kobo_device_minutes WHERE device_key = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER kobo_minutes_device_delete;
DROP TABLE kobo_device_minutes;
-- +goose StatementBegin
CREATE TRIGGER reading_log_kobo_minutes AFTER UPDATE OF spent_minutes ON kobo_reading
WHEN NEW.spent_minutes > COALESCE(OLD.spent_minutes, 0) AND OLD.spent_minutes IS NOT NULL
BEGIN
  INSERT INTO reading_log (source, at, book_id, minutes)
  VALUES ('library', NEW.last_modified, NEW.book_id, NEW.spent_minutes - OLD.spent_minutes);
END;
-- +goose StatementEnd
