-- name: SaveRegistry :exec
INSERT INTO registries (host, username, password_sealed, created_at) VALUES (?, ?, ?, ?)
ON CONFLICT (host) DO UPDATE SET username = excluded.username, password_sealed = excluded.password_sealed;

-- name: GetRegistry :one
SELECT * FROM registries WHERE host = ?;

-- name: ListRegistries :many
SELECT * FROM registries ORDER BY host;

-- name: DeleteRegistry :execrows
DELETE FROM registries WHERE host = ?;
