-- name: SaveSetting :exec
INSERT INTO settings (name, value) VALUES (?, ?)
ON CONFLICT (name) DO UPDATE SET value = excluded.value;

-- name: GetSetting :one
SELECT value FROM settings WHERE name = ?;

-- name: DeleteSetting :exec
DELETE FROM settings WHERE name = ?;
