package migrations

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Postgres reads the migrations recorded in the database behind pool.
type Postgres struct {
	pool *pgxpool.Pool
}

// NewPostgres returns a Reader over pool.
func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

// stateQuery tells whether the CLI has recorded migrations, and whether its engine already kept
// digests: it adds the column the next time it applies migrations.
const stateQuery = `
SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_class c
               JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
               WHERE n.nspname = 'baseveo_migrations' AND c.relname = 'schema_migrations'),
       EXISTS (SELECT 1 FROM pg_catalog.pg_attribute a
               JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
               JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
               WHERE n.nspname = 'baseveo_migrations' AND c.relname = 'schema_migrations'
                 AND a.attname = 'sha256' AND NOT a.attisdropped)`

// The engine applies files in byte order, whatever the collation of the database: the list and
// its pages follow the same one.
const (
	listQuery = `
SELECT version, applied_at, nullif(sha256, '')
FROM baseveo_migrations.schema_migrations
WHERE version COLLATE "C" > $1
ORDER BY version COLLATE "C"
LIMIT $2`
	listWithoutDigestsQuery = `
SELECT version, applied_at, NULL::text
FROM baseveo_migrations.schema_migrations
WHERE version COLLATE "C" > $1
ORDER BY version COLLATE "C"
LIMIT $2`
)

// List implements Reader. The transaction is read-only: a database without migrations stays
// without their schema.
func (postgres *Postgres) List(ctx context.Context, after string, limit int) (Page, error) {
	page := Page{Migrations: []Migration{}}
	err := pgx.BeginTxFunc(ctx, postgres.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(transaction pgx.Tx) error {
		var exists, hasDigests bool
		if err := transaction.QueryRow(ctx, stateQuery).Scan(&exists, &hasDigests); err != nil {
			return fmt.Errorf("look for the applied migrations: %w", err)
		}
		if !exists {
			return nil
		}
		query := listWithoutDigestsQuery
		if hasDigests {
			query = listQuery
		}
		// One more than asked tells whether another page follows.
		rows, err := transaction.Query(ctx, query, after, limit+1)
		if err != nil {
			return fmt.Errorf("query the applied migrations: %w", err)
		}
		page.Migrations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Migration, error) {
			var migration Migration
			err := row.Scan(&migration.Version, &migration.AppliedAt, &migration.SHA256)
			migration.AppliedAt = migration.AppliedAt.UTC()
			return migration, err
		})
		if err != nil {
			return fmt.Errorf("read the applied migrations: %w", err)
		}
		return nil
	})
	if err != nil {
		return Page{}, err
	}
	if len(page.Migrations) > limit {
		page.Migrations = page.Migrations[:limit]
		page.More = true
	}
	return page, nil
}
