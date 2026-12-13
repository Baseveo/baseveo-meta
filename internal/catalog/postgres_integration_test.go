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
		{Name: "tags_link", Columns: []string{"link_left", "link_right"}, ReferencedSchema: "meta_integration", ReferencedTable: "links", ReferencedColumns: []string{"left_id", "right_id"}, OnUpdate: "no action", OnDelete: "no action"},
		{Name: "tags_todo_id_fkey", Columns: []string{"todo_id"}, ReferencedSchema: "meta_integration", ReferencedTable: "todos", ReferencedColumns: []string{"id"}, OnUpdate: "no action", OnDelete: "no action"},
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

func TestTablesDescribeConstraintsAndRealtime(t *testing.T) {
	pool := connect(t)
	_, err := pool.Exec(context.Background(), `
		DROP PUBLICATION IF EXISTS baseveo_realtime;
		CREATE TABLE meta_integration.products (
			id int PRIMARY KEY,
			shop text, code text, price int,
			todo_id bigint REFERENCES meta_integration.todos ON UPDATE SET NULL ON DELETE CASCADE,
			CONSTRAINT z_code UNIQUE (code),
			CONSTRAINT a_shop_code UNIQUE (shop, code),
			CONSTRAINT z_price CHECK (price > 0),
			CONSTRAINT a_code CHECK (code <> '') NO INHERIT
		)`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := pool.Exec(context.Background(), "DROP PUBLICATION IF EXISTS baseveo_realtime")
		assert.NoError(t, err)
	})
	reader := catalog.NewPostgres(pool)

	before, err := reader.Tables(context.Background(), "meta_integration")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), "CREATE PUBLICATION baseveo_realtime FOR TABLE meta_integration.products")
	require.NoError(t, err)
	after, err := reader.Tables(context.Background(), "meta_integration")
	require.NoError(t, err)

	for _, table := range before {
		assert.False(t, table.Realtime, table.Name)
	}
	require.Len(t, after, 5)
	openTodos, products, todos := after[1], after[2], after[4]
	assert.True(t, products.Realtime)
	assert.False(t, todos.Realtime)
	assert.Equal(t, []catalog.UniqueConstraint{
		{Name: "a_shop_code", Columns: []string{"shop", "code"}},
		{Name: "z_code", Columns: []string{"code"}},
	}, products.UniqueConstraints)
	assert.Equal(t, []catalog.CheckConstraint{
		{Name: "a_code", Expression: "(code <> ''::text)"},
		{Name: "z_price", Expression: "(price > 0)"},
	}, products.CheckConstraints)
	require.Len(t, products.ForeignKeys, 1)
	assert.Equal(t, "set null", products.ForeignKeys[0].OnUpdate)
	assert.Equal(t, "cascade", products.ForeignKeys[0].OnDelete)

	assert.Equal(t, catalog.KindView, openTodos.Kind)
	assert.False(t, openTodos.Realtime)
	assert.Equal(t, []catalog.UniqueConstraint{}, openTodos.UniqueConstraints)
	assert.Equal(t, []catalog.CheckConstraint{}, openTodos.CheckConstraints)
	assert.Equal(t, []catalog.Constraint{}, openTodos.Constraints)
}

// Studio changes a constraint by dropping it and creating it again: its definition must bring
// back every option, whatever the search_path of the connection that read it.
func TestConstraintDefinitionsKeepEveryOption(t *testing.T) {
	pool := connect(t)
	_, err := pool.Exec(context.Background(), `
		CREATE TABLE meta_integration.bookings (
			id int CONSTRAINT a_primary PRIMARY KEY DEFERRABLE,
			room int, code text, during int4range, link_left int, link_right int
		);
		ALTER TABLE meta_integration.bookings
			ADD CONSTRAINT b_unique UNIQUE NULLS NOT DISTINCT (room, code) INCLUDE (during),
			ADD CONSTRAINT c_unique UNIQUE (code) DEFERRABLE INITIALLY DEFERRED,
			ADD CONSTRAINT d_check CHECK (room > 0) NO INHERIT NOT VALID,
			ADD CONSTRAINT e_check CHECK (room < 100) NOT ENFORCED,
			ADD CONSTRAINT f_exclusion EXCLUDE USING gist (during WITH &&) WHERE (room > 0),
			ADD CONSTRAINT g_foreign FOREIGN KEY (link_left, link_right) REFERENCES meta_integration.links (left_id, right_id) ON DELETE SET NULL (link_left),
			ADD CONSTRAINT h_foreign FOREIGN KEY (link_left, link_right) REFERENCES meta_integration.links (left_id, right_id) MATCH FULL DEFERRABLE NOT VALID`)
	require.NoError(t, err)
	config := pool.Config()
	config.ConnConfig.RuntimeParams["search_path"] = "meta_integration"
	local, err := pgxpool.NewWithConfig(context.Background(), config)
	require.NoError(t, err)
	t.Cleanup(local.Close)
	reader := catalog.NewPostgres(local)
	bookings := func() catalog.Table {
		tables, err := reader.Tables(context.Background(), "meta_integration")
		require.NoError(t, err)
		require.Equal(t, "bookings", tables[0].Name)
		return tables[0]
	}

	before := bookings()
	for _, constraint := range before.Constraints {
		_, err := pool.Exec(context.Background(), "ALTER TABLE meta_integration.bookings DROP CONSTRAINT "+constraint.Name+
			", ADD CONSTRAINT "+constraint.Name+" "+constraint.Definition)
		require.NoError(t, err, constraint.Definition)
	}
	after := bookings()

	assert.Equal(t, []catalog.Constraint{
		{Name: "a_primary", Type: "primary_key", Definition: "PRIMARY KEY (id) DEFERRABLE"},
		{Name: "b_unique", Type: "unique", Definition: "UNIQUE NULLS NOT DISTINCT (room, code) INCLUDE (during)"},
		{Name: "c_unique", Type: "unique", Definition: "UNIQUE (code) DEFERRABLE INITIALLY DEFERRED"},
		{Name: "d_check", Type: "check", Definition: "CHECK ((room > 0)) NO INHERIT NOT VALID"},
		{Name: "e_check", Type: "check", Definition: "CHECK ((room < 100)) NOT ENFORCED"},
		{Name: "f_exclusion", Type: "exclusion", Definition: "EXCLUDE USING gist (during WITH &&) WHERE ((room > 0))"},
		{Name: "g_foreign", Type: "foreign_key", Definition: "FOREIGN KEY (link_left, link_right) REFERENCES meta_integration.links(left_id, right_id) ON DELETE SET NULL (link_left)"},
		{Name: "h_foreign", Type: "foreign_key", Definition: "FOREIGN KEY (link_left, link_right) REFERENCES meta_integration.links(left_id, right_id) MATCH FULL DEFERRABLE NOT VALID"},
	}, before.Constraints)
	assert.Equal(t, before.Constraints, after.Constraints)
	assert.Equal(t, []catalog.UniqueConstraint{
		{Name: "b_unique", Columns: []string{"room", "code"}},
		{Name: "c_unique", Columns: []string{"code"}},
	}, before.UniqueConstraints)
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
