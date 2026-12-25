//go:build integration

package migrations_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/migrations"
)

// The tables of baseveo-go/migrate, before and after it recorded digests.
const (
	tableWithoutDigests = `CREATE SCHEMA baseveo_migrations;
		CREATE TABLE baseveo_migrations.schema_migrations (
			version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());`
	addDigests = `ALTER TABLE baseveo_migrations.schema_migrations ADD COLUMN sha256 text;`
)

func connect(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("BASEVEO_META_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BASEVEO_META_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	execute(t, pool, "DROP SCHEMA IF EXISTS baseveo_migrations CASCADE")
	t.Cleanup(func() { execute(t, pool, "DROP SCHEMA IF EXISTS baseveo_migrations CASCADE") })
	return pool
}

func execute(t *testing.T, pool *pgxpool.Pool, statements string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), statements)
	require.NoError(t, err)
}

func versions(page migrations.Page) []string {
	names := make([]string, 0, len(page.Migrations))
	for _, migration := range page.Migrations {
		names = append(names, migration.Version)
	}
	return names
}

func TestADatabaseWithoutMigrationsStaysUntouched(t *testing.T) {
	pool := connect(t)

	page, err := migrations.NewPostgres(pool).List(t.Context(), "", 100)

	require.NoError(t, err)
	assert.Equal(t, migrations.Page{Migrations: []migrations.Migration{}}, page)
	var exists bool
	require.NoError(t, pool.QueryRow(t.Context(), "SELECT to_regnamespace('baseveo_migrations') IS NOT NULL").Scan(&exists))
	assert.False(t, exists)
}

func TestOnlyCommittedProjectMigrationsAreListed(t *testing.T) {
	pool := connect(t)
	execute(t, pool, tableWithoutDigests+addDigests+`
		INSERT INTO baseveo_migrations.schema_migrations (version, sha256) VALUES ('0002_b.sql', 'bb'), ('0001_a.sql', 'aa');
		DROP SCHEMA IF EXISTS meta_service_history CASCADE;
		CREATE SCHEMA meta_service_history;
		CREATE TABLE meta_service_history.schema_migrations (LIKE baseveo_migrations.schema_migrations INCLUDING ALL);
		INSERT INTO meta_service_history.schema_migrations (version) VALUES ('0001_service.sql');`)
	t.Cleanup(func() { execute(t, pool, "DROP SCHEMA IF EXISTS meta_service_history CASCADE") })
	failure := errors.New("the migration failed")
	err := pgx.BeginFunc(t.Context(), pool, func(transaction pgx.Tx) error {
		_, err := transaction.Exec(t.Context(), "INSERT INTO baseveo_migrations.schema_migrations (version, sha256) VALUES ('0003_c.sql', 'cc')")
		require.NoError(t, err)
		return failure
	})
	require.ErrorIs(t, err, failure)

	page, err := migrations.NewPostgres(pool).List(t.Context(), "", 100)

	require.NoError(t, err)
	assert.Equal(t, []string{"0001_a.sql", "0002_b.sql"}, versions(page))
	assert.False(t, page.More)
	assert.Equal(t, "aa", *page.Migrations[0].SHA256)
	assert.False(t, page.Migrations[0].AppliedAt.IsZero())
}

func TestMigrationsOlderThanDigestsHaveNone(t *testing.T) {
	pool := connect(t)
	reader := migrations.NewPostgres(pool)
	execute(t, pool, tableWithoutDigests+"INSERT INTO baseveo_migrations.schema_migrations (version) VALUES ('0001_old.sql')")

	before, err := reader.List(t.Context(), "", 100)
	require.NoError(t, err)
	execute(t, pool, addDigests+"INSERT INTO baseveo_migrations.schema_migrations (version, sha256) VALUES ('0002_new.sql', 'bb')")
	after, err := reader.List(t.Context(), "", 100)
	require.NoError(t, err)

	require.Len(t, before.Migrations, 1)
	assert.Nil(t, before.Migrations[0].SHA256)
	require.Len(t, after.Migrations, 2)
	assert.Nil(t, after.Migrations[0].SHA256)
	assert.Equal(t, "bb", *after.Migrations[1].SHA256)
}

func TestPagesFollowEachOtherInByteOrder(t *testing.T) {
	pool := connect(t)
	execute(t, pool, tableWithoutDigests+`INSERT INTO baseveo_migrations.schema_migrations (version)
		VALUES ('0001_b.sql'), ('0001_B.sql'), ('0001_a.sql'), ('0002_é.sql'), ('0002_z.sql')`)
	reader := migrations.NewPostgres(pool)

	var pages [][]string
	after := ""
	for {
		page, err := reader.List(t.Context(), after, 2)
		require.NoError(t, err)
		pages = append(pages, versions(page))
		if !page.More {
			break
		}
		after = page.Migrations[len(page.Migrations)-1].Version
	}

	assert.Equal(t, [][]string{{"0001_B.sql", "0001_a.sql"}, {"0001_b.sql", "0002_z.sql"}, {"0002_é.sql"}}, pages)
}
