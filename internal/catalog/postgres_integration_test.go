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
		CREATE TABLE meta_integration.tags (
			todo_id bigint REFERENCES meta_integration.todos,
			link_right int, link_left int,
			CONSTRAINT tags_link FOREIGN KEY (link_left, link_right) REFERENCES meta_integration.links (left_id, right_id)
		);
		CREATE VIEW meta_integration.open_todos AS SELECT id, title FROM meta_integration.todos WHERE NOT done;
		DROP ROLE IF EXISTS meta_integration_reader;
		CREATE ROLE meta_integration_reader;
		CREATE POLICY "read open" ON meta_integration.todos FOR SELECT TO meta_integration_reader USING (NOT done);
		CREATE POLICY "anyone adds" ON meta_integration.todos AS RESTRICTIVE FOR INSERT WITH CHECK (title <> '');`)
	require.NoError(t, err)
	return pool
}

func TestTablesDescribeColumnsKeysAndKinds(t *testing.T) {
	reader := catalog.NewPostgres(connect(t))

	tables, err := reader.Tables(context.Background(), "meta_integration")

	require.NoError(t, err)
	require.Len(t, tables, 4)
	links, openTodos, tags, todos := tables[0], tables[1], tables[2], tables[3]

	assert.Empty(t, todos.ForeignKeys)
	assert.Equal(t, []catalog.ForeignKey{
		{Name: "tags_link", Columns: []string{"link_left", "link_right"}, ReferencedSchema: "meta_integration", ReferencedTable: "links", ReferencedColumns: []string{"left_id", "right_id"}},
		{Name: "tags_todo_id_fkey", Columns: []string{"todo_id"}, ReferencedSchema: "meta_integration", ReferencedTable: "todos", ReferencedColumns: []string{"id"}},
	}, tags.ForeignKeys)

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

func TestPoliciesDescribeCommandRolesAndExpressions(t *testing.T) {
	reader := catalog.NewPostgres(connect(t))

	policies, err := reader.Policies(context.Background(), "meta_integration")

	require.NoError(t, err)
	notDone := "(NOT done)"
	notEmpty := "(title <> ''::text)"
	assert.Equal(t, []catalog.Policy{
		{Table: "todos", Name: "anyone adds", Command: "INSERT", Permissive: false, Roles: []string{"public"}, WithCheck: &notEmpty},
		{Table: "todos", Name: "read open", Command: "SELECT", Permissive: true, Roles: []string{"meta_integration_reader"}, Using: &notDone},
	}, policies)
}

func TestPoliciesOfAMissingSchemaFail(t *testing.T) {
	reader := catalog.NewPostgres(connect(t))

	_, err := reader.Policies(context.Background(), "meta_nowhere")

	assert.ErrorIs(t, err, catalog.ErrSchemaNotFound)
}
