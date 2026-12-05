// Package catalog describes the tables and views of a Postgres database for Studio.
package catalog

import (
	"context"
	"errors"
)

// ErrSchemaNotFound reports a schema that does not exist.
var ErrSchemaNotFound = errors.New("schema not found")

// Table kinds, as Studio shows them.
const (
	KindTable            = "table"
	KindView             = "view"
	KindMaterializedView = "materialized_view"
	KindForeignTable     = "foreign_table"
)

// Column is one column of a table or view.
type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	// Default is the SQL expression of the default value, nil without one.
	Default *string `json:"default"`
	// Identity columns are filled by Postgres from a sequence.
	Identity bool `json:"identity"`
	// Generated columns are computed from other columns and cannot be written.
	Generated bool `json:"generated"`
}

// Table is a table or view of a schema.
type Table struct {
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	RowLevelSecurity bool   `json:"row_level_security"`
	// EstimatedRows comes from the planner statistics; nil before the first ANALYZE.
	EstimatedRows *int64   `json:"estimated_rows"`
	PrimaryKey    []string `json:"primary_key"`
	Columns       []Column `json:"columns"`
}

// Reader reads the catalog.
type Reader interface {
	// Schemas lists the schemas a project created, without the Postgres system schemas.
	Schemas(ctx context.Context) ([]string, error)
	// Tables lists the tables and views of schema, or fails with ErrSchemaNotFound.
	Tables(ctx context.Context, schema string) ([]Table, error)
}
