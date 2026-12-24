//go:build integration

package sqlrunner_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/sqlrunner"
)

func newRunner(t *testing.T, timeout time.Duration, maxRows int) *sqlrunner.Postgres {
	t.Helper()
	return newLimitedRunner(t, sqlrunner.Limits{
		StatementTimeout: timeout, QueryTimeout: time.Minute, MaxRows: maxRows, MaxResultBytes: 1 << 20, MaxConcurrent: 5,
	})
}

func newLimitedRunner(t *testing.T, limits sqlrunner.Limits) *sqlrunner.Postgres {
	t.Helper()
	databaseURL := os.Getenv("BASEVEO_META_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BASEVEO_META_TEST_DATABASE_URL is not set")
	}
	runner, err := sqlrunner.NewPostgres(databaseURL, "public", limits)
	require.NoError(t, err)
	return runner
}

func TestEveryStatementOfAScriptHasItsResult(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)

	results, err := runner.Run(context.Background(), `
		CREATE TEMPORARY TABLE notes (id int, body text);
		INSERT INTO notes VALUES (1, 'hello'), (2, NULL);
		SELECT id, body FROM notes ORDER BY id;`)

	require.NoError(t, err)
	require.Len(t, results, 3)
	assert.Equal(t, "CREATE TABLE", results[0].Command)
	assert.Equal(t, "INSERT 0 2", results[1].Command)
	hello, one, two := "hello", "1", "2"
	assert.Equal(t, sqlrunner.Result{
		Command: "SELECT 2",
		Columns: []sqlrunner.Column{{Name: "id", Type: "int4"}, {Name: "body", Type: "text"}},
		Rows:    [][]*string{{&one, &hello}, {&two, nil}},
	}, results[2])
}

func TestRowsBeyondTheLimitAreDropped(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 2)

	results, err := runner.Run(context.Background(), "SELECT generate_series(1, 5)")

	require.NoError(t, err)
	assert.Len(t, results[0].Rows, 2)
	assert.True(t, results[0].Truncated)
	assert.Equal(t, "SELECT 5", results[0].Command)
}

func TestAFailingStatementRollsBackTheScript(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	_, err := runner.Run(context.Background(), "DROP TABLE IF EXISTS public.meta_rollback; CREATE TABLE public.meta_rollback (id int)")
	require.NoError(t, err)

	_, err = runner.Run(context.Background(), "INSERT INTO public.meta_rollback VALUES (1); SELEC 2")

	var queryError *sqlrunner.QueryError
	require.ErrorAs(t, err, &queryError)
	assert.Equal(t, "42601", queryError.Code)
	assert.Equal(t, "syntax_error", queryError.Reason)
	assert.Positive(t, queryError.Position)
	results, err := runner.Run(context.Background(), "SELECT count(*) FROM public.meta_rollback; DROP TABLE public.meta_rollback")
	require.NoError(t, err)
	assert.Equal(t, "0", *results[0].Rows[0][0])
}

func TestConstraintErrorsNameTheirObjects(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	_, err := runner.Run(context.Background(), "DROP TABLE IF EXISTS public.meta_keys; CREATE TABLE public.meta_keys (id int PRIMARY KEY, title text NOT NULL)")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := runner.Run(context.Background(), "DROP TABLE public.meta_keys")
		assert.NoError(t, err)
	})

	_, err = runner.Run(context.Background(), "INSERT INTO public.meta_keys VALUES (1, NULL)")

	var queryError *sqlrunner.QueryError
	require.ErrorAs(t, err, &queryError)
	assert.Equal(t, "not_null_violation", queryError.Reason)
	assert.Equal(t, "meta_keys", queryError.Table)
	assert.Equal(t, "title", queryError.Column)
}

func TestSessionSettingsDoNotReachTheNextScript(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	_, err := runner.Run(context.Background(), "SET search_path TO nowhere; BEGIN")
	require.NoError(t, err)

	results, err := runner.Run(context.Background(), "SHOW search_path")

	require.NoError(t, err)
	assert.Equal(t, `"public"`, *results[0].Rows[0][0])
}

func TestUnqualifiedNamesLandInTheExposedSchema(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	_, err := runner.Run(context.Background(), `
		DROP SCHEMA IF EXISTS postgres CASCADE;
		CREATE SCHEMA postgres;
		DROP TABLE IF EXISTS public.meta_landing;
		CREATE TABLE meta_landing (id int)`)
	require.NoError(t, err)

	results, err := runner.Run(context.Background(), `
		SELECT relnamespace::regnamespace::text FROM pg_class WHERE relname = 'meta_landing';
		DROP TABLE public.meta_landing;
		DROP SCHEMA postgres`)

	require.NoError(t, err)
	assert.Equal(t, "public", *results[0].Rows[0][0])
}

func TestALongStatementIsStoppedByTheTimeout(t *testing.T) {
	runner := newRunner(t, 100*time.Millisecond, 100)

	_, err := runner.Run(context.Background(), "SELECT pg_sleep(5)")

	var queryError *sqlrunner.QueryError
	require.ErrorAs(t, err, &queryError)
	assert.True(t, queryError.TimedOut())
}

func TestACancelledScriptStopsInPostgres(t *testing.T) {
	runner := newRunner(t, time.Minute, 100)
	monitor, err := pgx.Connect(context.Background(), os.Getenv("BASEVEO_META_TEST_DATABASE_URL"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, monitor.Close(context.Background())) })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	_, err = runner.Run(ctx, "SELECT pg_sleep(30) AS meta_cancel_probe")

	require.ErrorIs(t, err, sqlrunner.ErrCancelled)
	assert.Eventually(t, func() bool {
		var running int
		scanErr := monitor.QueryRow(context.Background(),
			"SELECT count(*) FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%meta_cancel_probe%' AND pid <> pg_backend_pid()").Scan(&running)
		return scanErr == nil && running == 0
	}, 2*time.Second, 50*time.Millisecond)
}

func TestPostgresInfersTheTypeOfParameters(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	tests := []struct {
		name  string
		query string
		param *string
		want  *string
	}{
		{name: "int", query: "SELECT $1::int + 1", param: text("41"), want: text("42")},
		{name: "numeric keeps its zeros", query: "SELECT $1::numeric", param: text("1.10"), want: text("1.10")},
		{name: "jsonb", query: "SELECT $1::jsonb -> 'a'", param: text(`{"a":1}`), want: text("1")},
		{name: "timestamptz", query: "SELECT $1::timestamptz = '2026-01-01 00:00:00Z'", param: text("2026-01-01T01:00:00+01:00"), want: text("t")},
		{name: "uuid", query: "SELECT $1::uuid", param: text("2B0E4C5A-8F3D-4E1B-9C7A-1D2E3F405162"), want: text("2b0e4c5a-8f3d-4e1b-9c7a-1d2e3f405162")},
		{name: "array", query: "SELECT ($1::text[])[2]", param: text(`{milk,"a, b"}`), want: text("a, b")},
		{name: "null", query: "SELECT $1::text", param: nil, want: nil},
		{name: "empty string is not null", query: "SELECT $1::text", param: text(""), want: text("")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := runner.RunStatement(context.Background(), sqlrunner.Statement{Query: test.query, Params: []*string{test.param}})

			require.NoError(t, err)
			assert.Equal(t, [][]*string{{test.want}}, result.Rows)
		})
	}
}

// createTodos makes an empty table for one test, dropped at its end.
func createTodos(t *testing.T, runner *sqlrunner.Postgres, columns string) {
	t.Helper()
	_, err := runner.Run(context.Background(), "DROP TABLE IF EXISTS public.meta_todos; CREATE TABLE public.meta_todos ("+columns+")")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := runner.Run(context.Background(), "DROP TABLE public.meta_todos")
		assert.NoError(t, err)
	})
}

// titles reads the rows createTodos's table holds.
func titles(t *testing.T, runner *sqlrunner.Postgres) [][]*string {
	t.Helper()
	results, err := runner.Run(context.Background(), "SELECT title FROM public.meta_todos ORDER BY title")
	require.NoError(t, err)
	return results[0].Rows
}

func TestAParameterIsNeverRunAsSQL(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	createTodos(t, runner, "title text")
	attack := "'); DROP TABLE public.meta_todos; --"

	result, err := runner.RunStatement(context.Background(),
		sqlrunner.Statement{Query: "INSERT INTO meta_todos (title) VALUES ($1)", Params: []*string{&attack}})

	require.NoError(t, err)
	assert.Equal(t, "INSERT 0 1", result.Command)
	assert.Equal(t, [][]*string{{&attack}}, titles(t, runner))
}

func TestAParameterizedQueryIsOneStatement(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)

	_, err := runner.RunStatement(context.Background(), sqlrunner.Statement{Query: "SELECT 1; SELECT 2", Params: []*string{}})

	var queryError *sqlrunner.QueryError
	require.ErrorAs(t, err, &queryError)
	assert.Equal(t, "42601", queryError.Code)
	assert.Nil(t, queryError.Statement)
}

func TestABatchReturnsOneResultPerStatement(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	createTodos(t, runner, "title text")

	results, err := runner.RunBatch(context.Background(), []sqlrunner.Statement{
		{Query: "INSERT INTO meta_todos VALUES ($1), ($2)", Params: []*string{text("eggs"), text("milk")}},
		{Query: "DELETE FROM meta_todos WHERE title = $1", Params: []*string{text("eggs")}},
		{Query: "SELECT title FROM meta_todos"},
	})

	require.NoError(t, err)
	require.Len(t, results, 3)
	assert.Equal(t, "INSERT 0 2", results[0].Command)
	assert.Equal(t, "DELETE 1", results[1].Command)
	assert.Equal(t, [][]*string{{text("milk")}}, results[2].Rows)
	assert.Equal(t, [][]*string{{text("milk")}}, titles(t, runner))
}

func TestAFailingStatementRollsBackItsBatch(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	createTodos(t, runner, "title text NOT NULL")
	insert := "INSERT INTO meta_todos VALUES ($1)"

	_, err := runner.RunBatch(context.Background(), []sqlrunner.Statement{
		{Query: insert, Params: []*string{text("eggs")}},
		{Query: insert, Params: []*string{text("milk")}},
		{Query: insert, Params: []*string{nil}},
		{Query: insert, Params: []*string{text("bread")}},
	})

	var queryError *sqlrunner.QueryError
	require.ErrorAs(t, err, &queryError)
	assert.Equal(t, "not_null_violation", queryError.Reason)
	require.NotNil(t, queryError.Statement)
	assert.Equal(t, 2, *queryError.Statement)
	assert.Empty(t, titles(t, runner))
}

func TestABatchRefusedAtCommitNamesItsConstraintButNoStatement(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	createTodos(t, runner, "title text UNIQUE DEFERRABLE INITIALLY DEFERRED")
	insert := sqlrunner.Statement{Query: "INSERT INTO meta_todos VALUES ($1)", Params: []*string{text("milk")}}

	_, err := runner.RunBatch(context.Background(), []sqlrunner.Statement{insert, insert})

	var queryError *sqlrunner.QueryError
	require.ErrorAs(t, err, &queryError)
	assert.Equal(t, "unique_violation", queryError.Reason)
	assert.Equal(t, "meta_todos", queryError.Table)
	assert.Equal(t, "meta_todos_title_key", queryError.Constraint)
	assert.Equal(t, "Key (title)=(milk) already exists.", queryError.Detail)
	assert.Nil(t, queryError.Statement)
	assert.Empty(t, titles(t, runner))
}

func TestACancelledBatchStopsAndRollsBack(t *testing.T) {
	runner := newRunner(t, time.Minute, 100)
	createTodos(t, runner, "title text")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	_, err := runner.RunBatch(ctx, []sqlrunner.Statement{
		{Query: "INSERT INTO meta_todos VALUES ($1)", Params: []*string{text("milk")}},
		{Query: "SELECT pg_sleep($1)", Params: []*string{text("30")}},
	})

	require.ErrorIs(t, err, sqlrunner.ErrCancelled)
	assert.Empty(t, titles(t, runner))
}
