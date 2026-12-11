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
	databaseURL := os.Getenv("BASEVEO_META_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BASEVEO_META_TEST_DATABASE_URL is not set")
	}
	runner, err := sqlrunner.NewPostgres(databaseURL, "public", timeout, maxRows)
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
