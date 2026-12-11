package sqlrunner_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-meta/internal/sqlrunner"
)

type fakeRunner struct {
	results []sqlrunner.Result
	err     error
	script  *string
}

func (runner fakeRunner) Run(_ context.Context, script string) ([]sqlrunner.Result, error) {
	if runner.script != nil {
		*runner.script = script
	}
	return runner.results, runner.err
}

func post(t *testing.T, runner sqlrunner.Runner, body string) *httptest.ResponseRecorder {
	router := http.NewServeMux()
	sqlrunner.NewHandler(runner).Register(router, func(next http.Handler) http.Handler { return next })
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/query", strings.NewReader(body)))
	return recorder
}

func text(value string) *string { return &value }

func TestTheScriptRunsAndItsResultsComeBack(t *testing.T) {
	var received string
	runner := fakeRunner{script: &received, results: []sqlrunner.Result{{
		Command: "SELECT 1",
		Columns: []sqlrunner.Column{{Name: "title", Type: "text"}},
		Rows:    [][]*string{{text("milk")}, {nil}},
	}}}

	recorder := post(t, runner, `{"query":"SELECT title FROM todos"}`)

	assert.Equal(t, "SELECT title FROM todos", received)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"results":[{"command":"SELECT 1","columns":[{"name":"title","type":"text"}],"rows":[["milk"],[null]],"truncated":false}]}`,
		recorder.Body.String())
}

func TestPostgresErrorsComeBackWithTheirPosition(t *testing.T) {
	runner := fakeRunner{err: &sqlrunner.QueryError{Code: "42601", Message: `syntax error at or near "SELEC"`, Position: 1}}

	recorder := post(t, runner, `{"query":"SELEC 1"}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"query_failed","code":"42601","message":"syntax error at or near \"SELEC\"","position":1}`, recorder.Body.String())
}

func TestTheScriptRefusesBadRequests(t *testing.T) {
	tests := []struct {
		name       string
		runner     fakeRunner
		body       string
		wantStatus int
		wantError  string
	}{
		{name: "not JSON", body: "SELECT 1", wantStatus: http.StatusBadRequest, wantError: "invalid_query"},
		{name: "unknown field", body: `{"sql":"SELECT 1"}`, wantStatus: http.StatusBadRequest, wantError: "invalid_query"},
		{name: "empty script", runner: fakeRunner{err: sqlrunner.ErrEmptyScript}, body: `{"query":" "}`, wantStatus: http.StatusBadRequest, wantError: "invalid_query"},
		{name: "over 1 MiB", body: `{"query":"` + strings.Repeat("x", 1<<20) + `"}`, wantStatus: http.StatusRequestEntityTooLarge, wantError: "invalid_query"},
		{name: "timeout", runner: fakeRunner{err: &sqlrunner.QueryError{Code: "57014", Message: "canceling statement due to statement timeout"}}, body: `{"query":"SELECT pg_sleep(60)"}`, wantStatus: http.StatusServiceUnavailable, wantError: "statement_timeout"},
		{name: "database down", runner: fakeRunner{err: errors.New("connect: refused")}, body: `{"query":"SELECT 1"}`, wantStatus: http.StatusServiceUnavailable, wantError: "database_unavailable"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := post(t, test.runner, test.body)

			assert.Equal(t, test.wantStatus, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"error":"`+test.wantError+`"`)
		})
	}
}

func TestAScriptItsClientCancelledIsNotReportedAsATimeout(t *testing.T) {
	runner := fakeRunner{err: fmt.Errorf("%w: %w", sqlrunner.ErrCancelled, context.Canceled)}

	recorder := post(t, runner, `{"query":"SELECT pg_sleep(60)"}`)

	assert.Equal(t, 499, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"error":"query_cancelled"`)
}
