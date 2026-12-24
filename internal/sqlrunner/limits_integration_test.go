//go:build integration

package sqlrunner_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/sqlrunner"
)

// limits returns generous limits that a test narrows one at a time.
func limits(narrow func(*sqlrunner.Limits)) sqlrunner.Limits {
	limits := sqlrunner.Limits{
		StatementTimeout: 30 * time.Second, QueryTimeout: time.Minute, MaxRows: 1000, MaxResultBytes: 1 << 20, MaxConcurrent: 5,
	}
	narrow(&limits)
	return limits
}

// openConnections waits until meta has expected connections open on the database, and returns the last
// count it saw.
func openConnections(t *testing.T, expected int) int {
	t.Helper()
	monitor, err := pgx.Connect(t.Context(), os.Getenv("BASEVEO_META_TEST_DATABASE_URL"))
	require.NoError(t, err)
	defer func() { assert.NoError(t, monitor.Close(context.WithoutCancel(t.Context()))) }()
	count := -1
	for range 100 {
		require.NoError(t, monitor.QueryRow(t.Context(),
			"SELECT count(*) FROM pg_stat_activity WHERE application_name = 'baseveo-meta' AND datname = current_database()").Scan(&count))
		if count == expected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return count
}

func rowCounts(results []sqlrunner.Result) []int {
	counts := make([]int, len(results))
	for index, result := range results {
		counts[index] = len(result.Rows)
	}
	return counts
}

func TestTheResultsOfARequestShareOneBudgetInEveryProtocol(t *testing.T) {
	// A row holds one value of 968 bytes, which counts for 1000.
	const wide = "SELECT repeat('x', 968) FROM generate_series(1, 6)"
	tests := []struct {
		name     string
		run      func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error)
		expected []int
	}{
		{name: "script", expected: []int{6, 4, 0}, run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			return runner.Run(context.Background(), strings.Repeat(wide+";", 3))
		}},
		{name: "batch", expected: []int{6, 4, 0}, run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			return runner.RunBatch(context.Background(), []sqlrunner.Statement{{Query: wide}, {Query: wide}, {Query: wide}})
		}},
		{name: "statement", expected: []int{10}, run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			size := "968"
			result, err := runner.RunStatement(context.Background(), sqlrunner.Statement{
				Query: "SELECT repeat('x', $1) FROM generate_series(1, 12)", Params: []*string{&size},
			})
			return []sqlrunner.Result{result}, err
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := newLimitedRunner(t, limits(func(limits *sqlrunner.Limits) { limits.MaxResultBytes = 10_000 }))

			results, err := test.run(runner)

			require.NoError(t, err)
			assert.Equal(t, test.expected, rowCounts(results))
			last := results[len(results)-1]
			assert.True(t, last.Truncated)
			assert.Equal(t, sqlrunner.TruncatedByBytes, last.TruncatedBy)
		})
	}
}

func TestAResultCutByRowsSaysSo(t *testing.T) {
	runner := newLimitedRunner(t, limits(func(limits *sqlrunner.Limits) { limits.MaxRows = 2 }))

	results, err := runner.Run(context.Background(), "SELECT generate_series(1, 5); SELECT 1")

	require.NoError(t, err)
	assert.Equal(t, sqlrunner.TruncatedByRows, results[0].TruncatedBy)
	assert.Empty(t, results[1].TruncatedBy)
}

func TestATruncatedWriteIsCommittedInFull(t *testing.T) {
	runner := newLimitedRunner(t, limits(func(limits *sqlrunner.Limits) { limits.MaxResultBytes = 100 }))
	createTodos(t, runner, "title text")

	results, err := runner.Run(context.Background(), "INSERT INTO meta_todos SELECT repeat('x', 60) FROM generate_series(1, 50) RETURNING title")

	require.NoError(t, err)
	assert.True(t, results[0].Truncated)
	assert.Equal(t, "INSERT 0 50", results[0].Command)
	count, err := runner.Run(context.Background(), "SELECT count(*) FROM meta_todos")
	require.NoError(t, err)
	assert.Equal(t, "50", *count[0].Rows[0][0])
}

func TestTheQueryTimeoutCoversSuccessiveStatementsAndKeepsOnlyWhatWasCommitted(t *testing.T) {
	// No statement reaches its own timeout, and none can lift the other one.
	const sleeps = "SET statement_timeout = 0; SELECT pg_sleep(0.3); SELECT pg_sleep(0.3); SELECT pg_sleep(0.3)"
	tests := []struct {
		name string
		run  func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error)
		kept int
	}{
		{name: "script without a transaction of its own", run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			return runner.Run(context.Background(), "INSERT INTO meta_todos VALUES ('milk'); "+sleeps)
		}},
		{name: "script with an open transaction", run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			return runner.Run(context.Background(), "BEGIN; INSERT INTO meta_todos VALUES ('milk'); "+sleeps+"; COMMIT")
		}},
		{name: "script that committed before", kept: 1, run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			return runner.Run(context.Background(), "BEGIN; INSERT INTO meta_todos VALUES ('milk'); COMMIT; "+sleeps)
		}},
		{name: "batch", run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			return runner.RunBatch(context.Background(), []sqlrunner.Statement{
				{Query: "INSERT INTO meta_todos VALUES ('milk')"}, {Query: "SELECT pg_sleep(0.4)"}, {Query: "SELECT pg_sleep(0.4)"},
			})
		}},
		{name: "statement", run: func(runner *sqlrunner.Postgres) ([]sqlrunner.Result, error) {
			result, err := runner.RunStatement(context.Background(), sqlrunner.Statement{
				Query: "INSERT INTO meta_todos SELECT 'milk' FROM pg_sleep(2)", Params: []*string{},
			})
			return []sqlrunner.Result{result}, err
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			createTodos(t, newRunner(t, 5*time.Second, 100), "title text")
			runner := newLimitedRunner(t, limits(func(limits *sqlrunner.Limits) { limits.QueryTimeout = 600 * time.Millisecond }))

			_, err := test.run(runner)

			require.ErrorIs(t, err, sqlrunner.ErrQueryTimeout)
			assert.Zero(t, openConnections(t, 0))
			assert.Len(t, titles(t, runner), test.kept)
		})
	}
}

func TestQueriesBeyondTheLimitWaitThenAreRefusedWithoutAConnection(t *testing.T) {
	runner := newLimitedRunner(t, limits(func(limits *sqlrunner.Limits) { limits.MaxConcurrent = 2 }))
	var running sync.WaitGroup
	for range 2 {
		running.Go(func() {
			_, err := runner.Run(context.Background(), "SELECT pg_sleep(3)")
			assert.NoError(t, err)
		})
	}
	require.Equal(t, 2, openConnections(t, 2))

	_, refused := runner.Run(context.Background(), "SELECT 1")
	connections := openConnections(t, 2)
	// The two others end within the second that is left.
	_, accepted := runner.Run(context.Background(), "SELECT 1")

	require.ErrorIs(t, refused, sqlrunner.ErrTooManyQueries)
	assert.Equal(t, 2, connections)
	require.NoError(t, accepted)
	running.Wait()
}

// disconnectDuringAQuery sends a long query and gives up on it, as a closed browser tab does.
func disconnectDuringAQuery(ctx context.Context, server *httptest.Server) error {
	ctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/query", strings.NewReader(`{"query":"SELECT pg_sleep(30)"}`))
	if err != nil {
		return err
	}
	answer, err := server.Client().Do(request)
	if err != nil {
		return err
	}
	return answer.Body.Close()
}

func TestCapacityComesBackAfterClientsDisconnect(t *testing.T) {
	runner := newLimitedRunner(t, limits(func(limits *sqlrunner.Limits) { limits.MaxConcurrent = 3 }))
	router := http.NewServeMux()
	sqlrunner.NewHandler(runner).Register(router, func(next http.Handler) http.Handler { return next })
	server := httptest.NewServer(router)
	defer server.Close()

	for range 4 {
		var clients sync.WaitGroup
		for range 3 {
			clients.Go(func() {
				assert.ErrorIs(t, disconnectDuringAQuery(t.Context(), server), context.DeadlineExceeded)
			})
		}
		clients.Wait()
	}

	assert.Zero(t, openConnections(t, 0))
	_, err := runner.Run(context.Background(), "SELECT 1")
	assert.NoError(t, err)
}

func TestARowTooLargeForMemoryIsRefused(t *testing.T) {
	runner := newLimitedRunner(t, limits(func(*sqlrunner.Limits) {}))

	_, err := runner.Run(context.Background(), "SELECT repeat('x', 65 * 1024 * 1024)")

	require.ErrorIs(t, err, sqlrunner.ErrRowTooLarge)
	assert.Zero(t, openConnections(t, 0))
}
