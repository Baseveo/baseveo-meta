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
	// ForeignKeys are the table's references to other tables, for Studio's schema view.
	ForeignKeys []ForeignKey `json:"foreign_keys"`
	// UniqueConstraints leave out the primary key.
	UniqueConstraints []UniqueConstraint `json:"unique_constraints"`
	CheckConstraints  []CheckConstraint  `json:"check_constraints"`
	// Constraints are the table's keys and conditions as Postgres writes them, the primary key
	// and the options the other fields leave out included, to drop one and create it again.
	Constraints []Constraint `json:"constraints"`
	// Realtime tables are in the publication that baseveo-realtime broadcasts.
	Realtime bool `json:"realtime"`
}

// ForeignKey is a reference from columns of a table to the key of another table, maybe in
// another schema (auth.users, for instance).
type ForeignKey struct {
	Name              string   `json:"name"`
	Columns           []string `json:"columns"`
	ReferencedSchema  string   `json:"referenced_schema"`
	ReferencedTable   string   `json:"referenced_table"`
	ReferencedColumns []string `json:"referenced_columns"`
	// OnUpdate and OnDelete say what happens to the rows when the key they reference changes
	// or goes away: no action, restrict, cascade, set null or set default.
	OnUpdate string `json:"on_update"`
	OnDelete string `json:"on_delete"`
}

// UniqueConstraint keeps the values of its columns, taken together, different in every row.
type UniqueConstraint struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
}

// Constraint is a primary key, foreign key, unique, check or exclusion constraint.
type Constraint struct {
	Name string `json:"name"`
	// Type is primary_key, foreign_key, unique, check or exclusion.
	Type string `json:"type"`
	// Definition is what follows ADD CONSTRAINT name in ALTER TABLE, with names outside
	// pg_catalog qualified by their schema.
	Definition string `json:"definition"`
}

// CheckConstraint is a condition every row must satisfy.
type CheckConstraint struct {
	Name string `json:"name"`
	// Expression is the SQL inside CHECK (...), such as (price > 0).
	Expression string `json:"expression"`
}

// Policy is a row level security policy of a table.
type Policy struct {
	Table string `json:"table"`
	Name  string `json:"name"`
	// Command is ALL, SELECT, INSERT, UPDATE or DELETE.
	Command string `json:"command"`
	// Permissive policies are combined with OR, restrictive ones with AND.
	Permissive bool `json:"permissive"`
	// Roles the policy applies to; ["public"] means every role.
	Roles []string `json:"roles"`
	// Using is the expression that selects the rows a command sees, nil without one.
	Using *string `json:"using"`
	// WithCheck is the expression new and changed rows must satisfy, nil without one.
	WithCheck *string `json:"with_check"`
}

// Reader reads the catalog.
type Reader interface {
	// Schemas lists the schemas a project created, without the Postgres system schemas.
	Schemas(ctx context.Context) ([]string, error)
	// Tables lists the tables and views of schema, or fails with ErrSchemaNotFound.
	Tables(ctx context.Context, schema string) ([]Table, error)
	// Policies lists the policies of the tables of schema, or fails with ErrSchemaNotFound.
	Policies(ctx context.Context, schema string) ([]Policy, error)
}
