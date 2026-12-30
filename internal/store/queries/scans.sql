-- name: SaveScan :exec
INSERT INTO scans (image, at, result) VALUES (?, ?, ?)
ON CONFLICT (image) DO UPDATE SET at = excluded.at, result = excluded.result;

-- name: ListScans :many
SELECT * FROM scans;

-- name: DropOldScans :exec
DELETE FROM scans WHERE at < ?;
