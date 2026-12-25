// Package database wraps the pgx pool, transactions (propagated via context), migrations and helpers.
package database

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/apperr"
)

// Querier is satisfied by *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type DB struct {
	Pool *pgxpool.Pool
}

type txKey struct{}

func Open(ctx context.Context, url string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 20
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &DB{Pool: pool}, nil
}

func (d *DB) Close() { d.Pool.Close() }

// Q returns the transaction bound to ctx, or the pool.
func (d *DB) Q(ctx context.Context) Querier {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return d.Pool
}

// InTx reports whether ctx carries a transaction.
func InTx(ctx context.Context) bool {
	_, ok := ctx.Value(txKey{}).(pgx.Tx)
	return ok
}

// WithTx runs fn in a transaction. Nested calls reuse the outer transaction.
func (d *DB) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if InTx(ctx) {
		return fn(ctx)
	}
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Migrate applies embedded *.sql migrations in lexical order, each in its own transaction.
func (d *DB) Migrate(ctx context.Context, migrations fs.FS) ([]string, error) {
	if _, err := d.Pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, err
	}
	// Serialize concurrent migrators.
	conn, err := d.Pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(778899)`); err != nil {
		return nil, err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(778899)`) //nolint:errcheck

	entries, err := fs.ReadDir(migrations, ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var applied []string
	for _, name := range names {
		version := strings.TrimSuffix(name, ".sql")
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version=$1)`, version).Scan(&exists); err != nil {
			return applied, err
		}
		if exists {
			continue
		}
		body, err := fs.ReadFile(migrations, name)
		if err != nil {
			return applied, err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return applied, err
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ($1)`, version); err != nil {
			_ = tx.Rollback(ctx)
			return applied, err
		}
		if err := tx.Commit(ctx); err != nil {
			return applied, err
		}
		applied = append(applied, version)
	}
	return applied, nil
}

// CurrentVersion returns the latest applied migration version.
func (d *DB) CurrentVersion(ctx context.Context) (string, error) {
	var v string
	err := d.Pool.QueryRow(ctx, `SELECT coalesce(max(version),'') FROM schema_migrations`).Scan(&v)
	return v, err
}

// NextProjectCounter atomically allocates the next number of a per-project counter (e.g. task numbers).
func (d *DB) NextProjectCounter(ctx context.Context, projectID uuid.UUID, counter string) (int64, error) {
	var n int64
	err := d.Q(ctx).QueryRow(ctx, `
		INSERT INTO project_counters (project_id, counter, next_value) VALUES ($1, $2, 2)
		ON CONFLICT (project_id, counter) DO UPDATE SET next_value = project_counters.next_value + 1
		RETURNING next_value - 1`, projectID, counter).Scan(&n)
	return n, err
}

// NextGlobalCounter allocates the next number of a global counter (e.g. change numbers).
func (d *DB) NextGlobalCounter(ctx context.Context, counter string) (int64, error) {
	var n int64
	err := d.Q(ctx).QueryRow(ctx, `
		INSERT INTO global_counters (counter, next_value) VALUES ($1, 2)
		ON CONFLICT (counter) DO UPDATE SET next_value = global_counters.next_value + 1
		RETURNING next_value - 1`, counter).Scan(&n)
	return n, err
}

// MapError converts well-known PostgreSQL errors into application errors.
func MapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound("record")
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return apperr.Conflict("duplicate", "already exists").With("constraint", pg.ConstraintName)
		case "23503":
			return apperr.Rule("invalid_reference", "referenced object does not exist or belongs to another project").With("constraint", pg.ConstraintName)
		case "23514":
			return apperr.Rule("constraint_violation", pg.Message).With("constraint", pg.ConstraintName)
		case "22P02", "22007", "22008":
			return apperr.Validation(pg.Message)
		}
	}
	return err
}

// IsNoRows reports whether err is pgx.ErrNoRows.
func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// CollectRows scans rows into structs by `db` tags.
func CollectRows[T any](rows pgx.Rows, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[T])
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []T{}
	}
	return out, nil
}

// CollectOne scans exactly one row into a struct by `db` tags.
func CollectOne[T any](rows pgx.Rows, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByNameLax[T])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return zero, pgx.ErrNoRows
		}
		return zero, err
	}
	return v, nil
}
