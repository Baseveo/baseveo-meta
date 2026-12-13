package catalog_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-meta/internal/catalog"
)

type fakeReader struct {
	schemas  []string
	tables   []catalog.Table
	policies []catalog.Policy
	err      error
	// tablesErr, when set, is what Tables and Policies fail with instead of err.
	tablesErr error
}

func (reader fakeReader) Schemas(context.Context) ([]string, error) {
	return reader.schemas, reader.err
}

func (reader fakeReader) Tables(context.Context, string) ([]catalog.Table, error) {
	if reader.tablesErr != nil {
		return nil, reader.tablesErr
	}
	return reader.tables, reader.err
}

func (reader fakeReader) Policies(context.Context, string) ([]catalog.Policy, error) {
	if reader.tablesErr != nil {
		return nil, reader.tablesErr
	}
	return reader.policies, reader.err
}

func serve(t *testing.T, reader catalog.Reader, path string) *httptest.ResponseRecorder {
	router := http.NewServeMux()
	catalog.NewHandler(reader).Register(router, func(next http.Handler) http.Handler { return next })
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return recorder
}

func TestSchemasAreListed(t *testing.T) {
	recorder := serve(t, fakeReader{schemas: []string{"public", "shop"}}, "/schemas")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"schemas":["public","shop"]}`, recorder.Body.String())
}

func TestTablesComeWithTheirColumns(t *testing.T) {
	reader := fakeReader{tables: []catalog.Table{{
		Name: "todos", Kind: catalog.KindTable, PrimaryKey: []string{"id"},
		Columns: []catalog.Column{{Name: "id", Type: "bigint", Identity: true}},
		ForeignKeys: []catalog.ForeignKey{{
			Name: "todos_owner_fkey", Columns: []string{"owner"},
			ReferencedSchema: "auth", ReferencedTable: "users", ReferencedColumns: []string{"id"},
			OnUpdate: "no action", OnDelete: "cascade",
		}},
		UniqueConstraints: []catalog.UniqueConstraint{{Name: "todos_owner_title_key", Columns: []string{"owner", "title"}}},
		CheckConstraints:  []catalog.CheckConstraint{{Name: "todos_price_check", Expression: "(price > 0)"}},
		Constraints:       []catalog.Constraint{{Name: "todos_pkey", Type: "primary_key", Definition: "PRIMARY KEY (id)"}},
		Realtime:          true,
	}}}

	recorder := serve(t, reader, "/schemas/public/tables")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"tables":[{"name":"todos","kind":"table","row_level_security":false,"estimated_rows":null,
		"primary_key":["id"],"columns":[{"name":"id","type":"bigint","nullable":false,"default":null,"identity":true,"generated":false}],
		"foreign_keys":[{"name":"todos_owner_fkey","columns":["owner"],"referenced_schema":"auth","referenced_table":"users","referenced_columns":["id"],
			"on_update":"no action","on_delete":"cascade"}],
		"unique_constraints":[{"name":"todos_owner_title_key","columns":["owner","title"]}],
		"check_constraints":[{"name":"todos_price_check","expression":"(price > 0)"}],
		"constraints":[{"name":"todos_pkey","type":"primary_key","definition":"PRIMARY KEY (id)"}],"realtime":true}]}`,
		recorder.Body.String())
}

func TestPoliciesComeWithTheirRolesAndExpressions(t *testing.T) {
	ownRows := "(owner = baseveo.user_id())"
	reader := fakeReader{policies: []catalog.Policy{{
		Table: "todos", Name: "read own todos", Command: "SELECT", Permissive: true,
		Roles: []string{"authenticated"}, Using: &ownRows,
	}}}

	recorder := serve(t, reader, "/schemas/public/policies")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"policies":[{"table":"todos","name":"read own todos","command":"SELECT","permissive":true,
		"roles":["authenticated"],"using":"(owner = baseveo.user_id())","with_check":null}]}`, recorder.Body.String())
}

func TestAnUnknownSchemaListsTheSchemas(t *testing.T) {
	for _, path := range []string{"/schemas/nope/tables", "/schemas/nope/policies"} {
		t.Run(path, func(t *testing.T) {
			recorder := serve(t, fakeReader{schemas: []string{"public", "shop"}, tablesErr: catalog.ErrSchemaNotFound}, path)

			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.JSONEq(t, `{"error":"not_found","reason":"unknown_schema","message":"no schema \"nope\"","parameter":"schema","expected":["public","shop"]}`,
				recorder.Body.String())
		})
	}
}

func TestAnUnknownSchemaIsReportedEvenIfTheSchemasCannotBeListed(t *testing.T) {
	recorder := serve(t, fakeReader{err: errors.New("connection lost"), tablesErr: catalog.ErrSchemaNotFound}, "/schemas/nope/tables")

	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.JSONEq(t, `{"error":"not_found","reason":"unknown_schema","message":"no schema \"nope\"","parameter":"schema"}`, recorder.Body.String())
}

func TestADatabaseFailureHidesItsDetails(t *testing.T) {
	for _, path := range []string{"/schemas", "/schemas/public/tables", "/schemas/public/policies"} {
		t.Run(path, func(t *testing.T) {
			recorder := serve(t, fakeReader{err: errors.New("connection refused on 10.0.0.3")}, path)

			assert.Equal(t, http.StatusInternalServerError, recorder.Code)
			assert.NotContains(t, recorder.Body.String(), "10.0.0.3")
			assert.Contains(t, recorder.Body.String(), `"error":"internal_error"`)
		})
	}
}
