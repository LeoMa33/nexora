-- name: GetAccount :one
SELECT * FROM account WHERE id = 1;

-- name: CreateAccount :exec
INSERT INTO account (id, handle, password_hash, totp_sealed, totp_step, created_at) VALUES (1, ?, ?, ?, ?, ?);

-- name: SetPassword :exec
UPDATE account SET password_hash = ? WHERE id = 1;

-- name: UseTotpStep :execrows
UPDATE account SET totp_step = sqlc.arg(step) WHERE id = 1 AND totp_step < sqlc.arg(step);

-- name: DeleteAccount :exec
DELETE FROM account;

-- name: ListPasskeys :many
SELECT * FROM passkeys ORDER BY created_at;

-- name: AddPasskey :exec
INSERT INTO passkeys (id, name, credential, created_at) VALUES (?, ?, ?, ?);

-- name: UsePasskey :exec
UPDATE passkeys SET credential = ?, used_at = ? WHERE id = ?;

-- name: DeletePasskey :execrows
DELETE FROM passkeys WHERE id = ?;

-- name: DeletePasskeys :exec
DELETE FROM passkeys;

-- name: CreateSession :exec
INSERT INTO sessions (id, token_hash, method, agent, created_at, seen_at, fresh_at) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetSession :one
SELECT * FROM sessions WHERE token_hash = ?;

-- name: ListSessions :many
SELECT * FROM sessions ORDER BY seen_at DESC;

-- name: SeeSession :exec
UPDATE sessions SET seen_at = ? WHERE id = ?;

-- name: FreshenSession :exec
UPDATE sessions SET fresh_at = ? WHERE id = ?;

-- name: DeleteSession :execrows
DELETE FROM sessions WHERE id = ?;

-- name: DeleteOtherSessions :exec
DELETE FROM sessions WHERE id <> ?;

-- name: DeleteOldSessions :exec
DELETE FROM sessions WHERE seen_at < sqlc.arg(seen_before) OR created_at < sqlc.arg(created_before);

-- name: DeleteSessions :exec
DELETE FROM sessions;

-- name: AddJournal :exec
INSERT INTO journal (at, action, detail) VALUES (?, ?, ?);

-- name: ListJournal :many
SELECT * FROM journal ORDER BY id DESC LIMIT ?;
