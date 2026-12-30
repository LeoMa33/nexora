// Package store ouvre la base SQLite et la met à jour.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/LeoMa33/nexora/internal/store/db"
)

//go:generate sqlc generate -f ../../sqlc.yaml

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct {
	*db.Queries
	conn *sql.DB
}

func Open(ctx context.Context, dir string) (*Store, error) {
	dsn := "file:" + filepath.Join(dir, "nexora.db") +
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, files)
	if err != nil {
		return nil, err
	}
	if _, err := provider.Up(ctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("mettre à jour la base : %w", err)
	}
	return &Store{Queries: db.New(conn), conn: conn}, nil
}

func (s *Store) Close() error { return s.conn.Close() }

// Tx exécute plusieurs requêtes ensemble : toutes réussissent, ou aucune.
func (s *Store) Tx(ctx context.Context, run func(*db.Queries) error) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(s.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
