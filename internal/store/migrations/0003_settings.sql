-- +goose Up
-- Une valeur sensible y est chiffrée avec la clé de Nexora.
CREATE TABLE settings (
  name TEXT PRIMARY KEY,
  value BLOB NOT NULL
) STRICT;

-- +goose Down
DROP TABLE settings;
