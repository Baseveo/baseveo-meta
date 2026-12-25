package migrations_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-meta/internal/identity"
	"github.com/baseveo/baseveo-meta/internal/migrations"
)

type fakeReader struct {
	page  migrations.Page
	err   error
	calls int
	after string
	limit int
}

func (reader *fakeReader) List(_ context.Context, after string, limit int) (migrations.Page, error) {
	reader.calls++
	reader.after, reader.limit = after, limit
	return reader.page, reader.err
}

func serve(t *testing.T, reader migrations.Reader, path, role string) *httptest.ResponseRecorder {
	t.Helper()
	router := http.NewServeMux()
	migrations.NewHandler(reader).Register(router, identity.RequireServiceRole)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	if role != "" {
		request.Header.Set(identity.RoleHeader, role)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestMigrationsComeWithAndWithoutADigest(t *testing.T) {
	digest := "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	appliedAt := time.Date(2026, 12, 25, 16, 30, 0, 0, time.UTC)
	reader := &fakeReader{page: migrations.Page{Migrations: []migrations.Migration{
		{Version: "20261201090000_todos.sql", AppliedAt: appliedAt},
		{Version: "20261225163000_tags.sql", AppliedAt: appliedAt, SHA256: &digest},
	}}}

	recorder := serve(t, reader, "/migrations", identity.ServiceRole)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"migrations":[
		{"version":"20261201090000_todos.sql","applied_at":"2026-12-25T16:30:00Z","sha256":null},
		{"version":"20261225163000_tags.sql","applied_at":"2026-12-25T16:30:00Z","sha256":"`+digest+`"}],
		"next_after":null}`, recorder.Body.String())
	assert.Equal(t, 100, reader.limit)
	assert.Empty(t, reader.after)
}

func TestNoMigrationIsAnEmptyList(t *testing.T) {
	recorder := serve(t, &fakeReader{page: migrations.Page{Migrations: []migrations.Migration{}}}, "/migrations", identity.ServiceRole)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"migrations":[],"next_after":null}`, recorder.Body.String())
}

func TestAPageGivesTheStartOfTheNextOne(t *testing.T) {
	reader := &fakeReader{page: migrations.Page{Migrations: []migrations.Migration{{Version: "0002_b.sql"}}, More: true}}

	recorder := serve(t, reader, "/migrations?limit=1&after=0001_a.sql", identity.ServiceRole)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"next_after":"0002_b.sql"`)
	assert.Equal(t, 1, reader.limit)
	assert.Equal(t, "0001_a.sql", reader.after)
}

func TestInvalidParametersAreRefused(t *testing.T) {
	for name, test := range map[string]struct{ query, reason, parameter string }{
		"text limit":       {"limit=ten", "invalid_integer", "limit"},
		"zero limit":       {"limit=0", "out_of_range", "limit"},
		"negative limit":   {"limit=-1", "out_of_range", "limit"},
		"limit too large":  {"limit=1001", "out_of_range", "limit"},
		"limit over int64": {"limit=99999999999999999999", "out_of_range", "limit"},
		"NUL in after":     {"after=a%00b", "invalid_version", "after"},
		"after not UTF-8":  {"after=%ff", "invalid_version", "after"},
	} {
		t.Run(name, func(t *testing.T) {
			reader := &fakeReader{}

			recorder := serve(t, reader, "/migrations?"+test.query, identity.ServiceRole)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"error":"invalid_input"`)
			assert.Contains(t, recorder.Body.String(), `"reason":"`+test.reason+`"`)
			assert.Contains(t, recorder.Body.String(), `"parameter":"`+test.parameter+`"`)
			assert.Zero(t, reader.calls)
		})
	}
}

func TestOnlyTheServiceRoleReadsMigrations(t *testing.T) {
	for role, status := range map[string]int{
		"": http.StatusUnauthorized, "anon": http.StatusForbidden, "authenticated": http.StatusForbidden,
	} {
		t.Run("role "+role, func(t *testing.T) {
			reader := &fakeReader{}

			recorder := serve(t, reader, "/migrations", role)

			assert.Equal(t, status, recorder.Code)
			assert.Zero(t, reader.calls)
		})
	}
}

func TestADatabaseFailureHidesItsDetails(t *testing.T) {
	recorder := serve(t, &fakeReader{err: errors.New("connection refused on 10.0.0.3")}, "/migrations", identity.ServiceRole)

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"error":"internal_error"`)
	assert.NotContains(t, recorder.Body.String(), "10.0.0.3")
}
