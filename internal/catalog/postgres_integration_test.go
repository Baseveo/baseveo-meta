//go:build integration

package catalog_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/catalog"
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
	_, err = pool.Exec(context.Background(), `
		DROP SCHEMA IF EXISTS meta_integration CASCADE;
		CREATE SCHEMA meta_integration;
		CREATE TABLE meta_integration.todos (
			id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			title text NOT NULL DEFAULT 'untitled',
			done boolean,
			shout text GENERATED ALWAYS AS (upper(title)) STORED
		);
		ALTER TABLE meta_integration.todos ENABLE ROW LEVEL SECURITY;
		CREATE TABLE meta_integration.links (left_id int, right_id int, PRIMARY KEY (right_id, left_id));
		CREATE VIEW meta_integration.open_todos AS SELECT id, title FROM meta_integration.todos WHERE NOT done;`)
	require.NoError(t, err)
	return pool
}

func TestTablesDescribeColumnsKeysAndKinds(t *testing.T) {
	reader := catalog.NewPostgres(connect(t))

	tables, err := reader.Tables(context.Background(), "meta_integration")

	require.NoError(t, err)
	require.Len(t, tables, 3)
	links, openTodos, todos := tables[0], tables[1], tables[2]

	assert.Equal(t, []string{"right_id", "left_id"}, links.PrimaryKey)
	assert.Equal(t, catalog.KindView, openTodos.Kind)
	assert.Empty(t, openTodos.PrimaryKey)

	assert.True(t, todos.RowLevelSecurity)
	assert.Equal(t, []string{"id"}, todos.PrimaryKey)
	untitled := "'untitled'::text"
	assert.Equal(t, []catalog.Column{
		{Name: "id", Type: "bigint", Identity: true},
		{Name: "title", Type: "text", Default: &untitled},
		{Name: "done", Type: "boolean", Nullable: true},
		{Name: "shout", Type: "text", Nullable: true, Generated: true},
	}, todos.Columns)
}

func TestTablesOfAMissingSchemaFail(t *testing.T) {
	reader := catalog.NewPostgres(connect(t))

	_, err := reader.Tables(context.Background(), "meta_nowhere")

	assert.ErrorIs(t, err, catalog.ErrSchemaNotFound)
}

func TestSchemasLeaveOutPostgresInternals(t *testing.T) {
	reader := catalog.NewPostgres(connect(t))

	schemas, err := reader.Schemas(context.Background())

	require.NoError(t, err)
	assert.Contains(t, schemas, "meta_integration")
	assert.NotContains(t, schemas, "pg_catalog")
	assert.NotContains(t, schemas, "information_schema")
}
