// Package migrate applies embedded SQL migrations in file name order.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"
)

// lockKey is the advisory lock every migrate run takes, so two runs can't
// race. Advisory locks are per database, so one key serves every service.
const lockKey = 7_391_204_001

// Run applies each *.sql file in fsys that migrations.schema_migrations
// doesn't record, each in its own transaction with its version row. The
// migrations schema must exist; db-bootstrap creates it.
func Run(ctx context.Context, conn *pgx.Conn, fsys fs.FS) (err error) {
	if _, err := conn.Exec(ctx, `select pg_advisory_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("take migration lock: %w", err)
	}
	defer func() {
		if _, uerr := conn.Exec(context.Background(), `select pg_advisory_unlock($1)`, lockKey); uerr != nil {
			err = errors.Join(err, fmt.Errorf("release migration lock: %w", uerr))
		}
	}()
	if _, err := conn.Exec(ctx, `create table if not exists migrations.schema_migrations (version text primary key)`); err != nil {
		return fmt.Errorf("create migrations.schema_migrations: %w", err)
	}
	rows, err := conn.Query(ctx, `select version from migrations.schema_migrations`)
	if err != nil {
		return fmt.Errorf("read migrations.schema_migrations: %w", err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("read migrations.schema_migrations: %w", err)
	}
	applied := map[string]bool{}
	for _, v := range versions {
		applied[v] = true
	}
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return err
	}
	for _, f := range pending(files, applied) {
		sql, err := fs.ReadFile(fsys, f)
		if err != nil {
			return err
		}
		if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `insert into migrations.schema_migrations (version) values ($1)`, f)
			return err
		}); err != nil {
			return fmt.Errorf("migration %s: %w", f, err)
		}
		slog.InfoContext(ctx, "migration applied", "version", f)
	}
	return nil
}

// pending returns the files not yet applied, in name order.
func pending(files []string, applied map[string]bool) []string {
	var out []string
	for _, f := range files {
		if !applied[f] {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}
