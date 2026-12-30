-- +goose Up
CREATE TABLE samples (
  subject TEXT NOT NULL,
  at INTEGER NOT NULL,
  cpu REAL NOT NULL,
  cpu_max REAL NOT NULL,
  memory REAL NOT NULL,
  memory_max REAL NOT NULL,
  rx REAL NOT NULL,
  tx REAL NOT NULL,
  disk REAL NOT NULL,
  PRIMARY KEY (subject, at)
) STRICT, WITHOUT ROWID;

CREATE TABLE events (
  id INTEGER PRIMARY KEY,
  at INTEGER NOT NULL,
  last_at INTEGER NOT NULL,
  count INTEGER NOT NULL,
  subject TEXT NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  tone TEXT NOT NULL,
  text TEXT NOT NULL
) STRICT;
CREATE INDEX events_at ON events (last_at);
CREATE INDEX events_subject ON events (subject, last_at);

-- +goose Down
DROP TABLE events;
DROP TABLE samples;
