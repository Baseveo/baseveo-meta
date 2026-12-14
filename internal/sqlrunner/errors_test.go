package sqlrunner_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-meta/internal/sqlrunner"
)

func TestPostgresErrorsComeBackWithTheirReasonAndObjects(t *testing.T) {
	runner := fakeRunner{err: &sqlrunner.QueryError{
		Code: "23505", Reason: "unique_violation", Message: `duplicate key value violates unique constraint "todos_pkey"`,
		Detail: "Key (id)=(1) already exists.", Table: "todos", Constraint: "todos_pkey",
	}}

	recorder := post(t, runner, `{"query":"INSERT INTO todos VALUES (1)"}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"query_failed","code":"23505","reason":"unique_violation",
		"message":"duplicate key value violates unique constraint \"todos_pkey\"","detail":"Key (id)=(1) already exists.",
		"table":"todos","constraint":"todos_pkey"}`, recorder.Body.String())
}

func TestABatchErrorNamesItsStatement(t *testing.T) {
	first := 0
	runner := fakeRunner{err: &sqlrunner.QueryError{Code: "42601", Message: "syntax error", Statement: &first}}

	recorder := post(t, runner, `{"statements":[{"query":"SELEC 1"}]}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"query_failed","code":"42601","message":"syntax error","statement":0}`, recorder.Body.String())
}

func TestBadBodiesSayWhatIsWrong(t *testing.T) {
	tests := []struct {
		name     string
		runner   fakeRunner
		body     string
		status   int
		expected string
	}{
		{
			name: "broken JSON", body: `{"query": SELECT}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"invalid_json","message":"request body must be a JSON object","parameter":"body","position":11}`,
		},
		{
			name: "unknown field", body: `{"sql":"SELECT 1"}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"unknown_field","message":"unknown field \"sql\"","parameter":"sql","expected":["query","params","statements"]}`,
		},
		{
			name: "wrong type", body: `{"query":1}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"invalid_field_type","message":"field \"query\" must be a string","parameter":"query"}`,
		},
		{
			name: "empty script", runner: fakeRunner{err: sqlrunner.ErrEmptyScript}, body: `{"query":" "}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"empty_query","message":"the query is empty","parameter":"query"}`,
		},
		{
			name: "neither a query nor statements", body: `{}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"query_and_statements","message":"give either \"query\" or \"statements\"","parameter":"body"}`,
		},
		{
			name: "a query and statements", body: `{"query":"SELECT 1","statements":[{"query":"SELECT 1"}]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"query_and_statements","message":"give either \"query\" or \"statements\"","parameter":"body"}`,
		},
		{
			name: "parameters next to statements", body: `{"params":["1"],"statements":[{"query":"SELECT $1"}]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"query_and_statements","message":"\"params\" goes with \"query\": each of the \"statements\" has its own","parameter":"params"}`,
		},
		{
			name: "number parameter", body: `{"query":"SELECT $1","params":[1]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"invalid_field_type","message":"field \"params.0\" must be a string","parameter":"params.0"}`,
		},
		{
			name: "boolean parameter", body: `{"query":"SELECT $1","params":["1",true]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"invalid_field_type","message":"field \"params.1\" must be a string","parameter":"params.1"}`,
		},
		{
			name: "number parameter in a batch", body: `{"statements":[{"query":"SELECT $1","params":[1]}]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"invalid_field_type","message":"field \"statements.0.params.0\" must be a string","parameter":"statements.0.params.0"}`,
		},
		{
			name: "empty query with parameters", body: `{"query":" ","params":[]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"empty_query","message":"the query is empty","parameter":"query"}`,
		},
		{
			name: "empty batch", body: `{"statements":[]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"empty_query","message":"\"statements\" is empty","parameter":"statements"}`,
		},
		{
			name: "empty statement in a batch", body: `{"statements":[{"query":"SELECT 1"},{"params":["1"]}]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"empty_query","message":"statement 1 is empty","parameter":"statements.1.query"}`,
		},
		{
			name: "over 1000 statements", body: batchOf(1001), status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"too_many_statements","message":"a batch holds at most 1000 statements","parameter":"statements","expected":["1 to 1000 statements"]}`,
		},
		{
			name: "over 65535 parameters", body: `{"query":"SELECT 1","params":[` + strings.Repeat("null,", sqlrunner.MaxParams) + `null]}`, status: http.StatusBadRequest,
			expected: `{"error":"invalid_query","reason":"too_many_params","message":"the query has more than 65535 parameters","parameter":"params"}`,
		},
		{
			name: "over 1 MiB", body: `{"query":"` + strings.Repeat("x", 1<<20) + `"}`, status: http.StatusRequestEntityTooLarge,
			expected: `{"error":"invalid_query","reason":"body_too_large","message":"request body must not exceed 1 MiB","parameter":"body"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := post(t, test.runner, test.body)

			assert.Equal(t, test.status, recorder.Code)
			assert.Equal(t, "nosniff", recorder.Header().Get("X-Content-Type-Options"))
			assert.JSONEq(t, test.expected, recorder.Body.String())
		})
	}
}
