-- +goose Up
-- Le mot de passe est chiffré avec la clé de Nexora.
CREATE TABLE registries (
  host TEXT PRIMARY KEY,
  username TEXT NOT NULL,
  password_sealed BLOB NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;

-- +goose Down
DROP TABLE registries;
