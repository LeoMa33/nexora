-- name: SaveSample :exec
INSERT INTO samples (subject, at, cpu, cpu_max, memory, memory_max, rx, tx, disk) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (subject, at) DO UPDATE SET cpu = excluded.cpu, cpu_max = max(cpu_max, excluded.cpu_max),
  memory = excluded.memory, memory_max = max(memory_max, excluded.memory_max), rx = excluded.rx, tx = excluded.tx, disk = excluded.disk;

-- name: ListSamples :many
SELECT CAST(at / CAST(sqlc.arg(step) AS INTEGER) * CAST(sqlc.arg(step) AS INTEGER) AS INTEGER) AS slot,
  CAST(AVG(cpu) AS REAL) AS cpu, CAST(MAX(cpu_max) AS REAL) AS cpu_max,
  CAST(AVG(memory) AS REAL) AS memory, CAST(MAX(memory_max) AS REAL) AS memory_max,
  CAST(AVG(rx) AS REAL) AS rx, CAST(AVG(tx) AS REAL) AS tx, CAST(MAX(disk) AS REAL) AS disk
FROM samples WHERE subject = sqlc.arg(subject) AND at >= sqlc.arg(since) GROUP BY slot ORDER BY slot;

-- name: DropOldSamples :exec
DELETE FROM samples WHERE at < ?;

-- name: AddEvent :exec
INSERT INTO events (at, last_at, count, subject, name, kind, tone, text) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: LastEvent :one
SELECT * FROM events WHERE subject = ? AND kind = ? ORDER BY last_at DESC, id DESC LIMIT 1;

-- name: RepeatEvent :exec
UPDATE events SET last_at = ?, count = count + ?, text = ? WHERE id = ?;

-- name: ListEvents :many
SELECT * FROM events ORDER BY last_at DESC, id DESC LIMIT ?;

-- name: ListEventsOf :many
SELECT * FROM events WHERE subject = ? ORDER BY last_at DESC, id DESC LIMIT ?;

-- name: DropOldEvents :exec
DELETE FROM events WHERE last_at < ?;

-- name: DropOldJournal :exec
DELETE FROM journal WHERE at < ?;
