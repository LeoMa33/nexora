-- +goose Up
CREATE TABLE scans (
  image TEXT PRIMARY KEY,
  at INTEGER NOT NULL,
  result BLOB NOT NULL
) STRICT;

-- +goose Down
DROP TABLE scans;
