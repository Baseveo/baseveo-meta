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
			expected: `{"error":"invalid_query","reason":"unknown_field","message":"unknown field \"sql\"","parameter":"sql","expected":["query"]}`,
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
			name: "over 1 MiB", body: `{"query":"` + strings.Repeat("x", 1<<20) + `"}`, status: http.StatusRequestEntityTooLarge,
			expected: `{"error":"body_too_large","message":"the script is over 1 MiB","parameter":"body"}`,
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

func TestConditionNamesFollowThePostgresManual(t *testing.T) {
	tests := []struct {
		code     string
		expected string
	}{
		{code: "42P01", expected: "undefined_table"},
		{code: "42703", expected: "undefined_column"},
		{code: "42601", expected: "syntax_error"},
		{code: "22P02", expected: "invalid_text_representation"},
		{code: "22999", expected: "data_exception"},
		{code: "23999", expected: "integrity_constraint_violation"},
		{code: "XX000", expected: "internal_error"},
		{code: "ZZ999", expected: ""},
	}
	for _, test := range tests {
		t.Run(test.code, func(t *testing.T) {
			name := sqlrunner.ConditionName(test.code)

			assert.Equal(t, test.expected, name)
		})
	}
}
