// Package sqlrunner runs the SQL typed in the Studio editor.
package sqlrunner

import (
	"context"
	"errors"
)

// Column describes one column of a result.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Result is the outcome of one statement of a script.
type Result struct {
	// Command is the Postgres command tag, such as "SELECT 3" or "CREATE TABLE".
	Command string   `json:"command"`
	Columns []Column `json:"columns"`
	// Rows hold values as Postgres prints them, nil for NULL.
	Rows [][]*string `json:"rows"`
	// Truncated is true when the statement returned more rows than Rows holds. The statement ran
	// to its end all the same: its writes are not undone.
	Truncated bool `json:"truncated"`
	// TruncatedBy names the limit that Truncated comes from.
	TruncatedBy TruncationCause `json:"truncated_by,omitempty"`
}

// TruncationCause is the limit that cut a result.
type TruncationCause string

// The limits that can cut a result.
const (
	TruncatedByRows  TruncationCause = "rows"
	TruncatedByBytes TruncationCause = "bytes"
)

// Statement is one SQL statement whose values travel apart from its text.
type Statement struct {
	// Query holds exactly one statement, with a placeholder ($1, $2) for each value.
	Query string
	// Params are the values in the text form Postgres reads and prints, nil for NULL. Postgres
	// converts each one to the type its placeholder has in Query.
	Params []*string
}

// MaxParams is how many values one statement can carry: the Postgres protocol counts them on
// 16 bits.
const MaxParams = 1<<16 - 1

// QueryError is an error Postgres reported for the script, such as a syntax error.
type QueryError struct {
	Code string `json:"code"`
	// Reason is the condition name of Code, such as unique_violation.
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message"`
	// Detail is sent as is: only the service_role key reaches meta, and it sees every row.
	Detail     string `json:"detail,omitempty"`
	Hint       string `json:"hint,omitempty"`
	Table      string `json:"table,omitempty"`
	Column     string `json:"column,omitempty"`
	Constraint string `json:"constraint,omitempty"`
	// Position is the 1-based character where the error was found, 0 when unknown.
	Position int32 `json:"position,omitempty"`
	// Statement is the index from 0 of the statement at fault in a batch. It is nil for a script
	// or a single statement, and for an error found when the batch commits, such as a deferred
	// constraint.
	Statement *int `json:"statement,omitempty"`
}

func (queryError *QueryError) Error() string {
	return queryError.Code + ": " + queryError.Message
}

// queryCanceledCode is the SQLSTATE of a statement stopped by statement_timeout.
const queryCanceledCode = "57014"

// TimedOut reports whether the script was stopped by the statement timeout.
func (queryError *QueryError) TimedOut() bool {
	return queryError.Code == queryCanceledCode
}

// ErrCancelled reports a script stopped because its caller went away, such as Studio's Cancel
// button closing the request.
var ErrCancelled = errors.New("script cancelled")

// The errors of the limits that stop a request. None tells whether writes were kept: a script
// that holds its own COMMIT may have committed some before it was stopped.
var (
	// ErrTooManyQueries reports a request refused before it ran, as too many others are running.
	ErrTooManyQueries = errors.New("too many queries are running")
	// ErrQueryTimeout reports a request stopped because all its statements together took too long.
	ErrQueryTimeout = errors.New("query timeout")
	// ErrRowTooLarge reports a request stopped at a row too large to hold in memory.
	ErrRowTooLarge = errors.New("row too large")
)

// ErrEmptyScript reports a script with nothing to run.
var ErrEmptyScript = errors.New("empty script")

// Runner runs SQL scripts and parameterized statements.
type Runner interface {
	// Run runs every statement of script and returns one Result per statement. A failing
	// statement stops the script and comes back as a *QueryError.
	Run(ctx context.Context, script string) ([]Result, error)
	// RunStatement runs one statement in a transaction of its own.
	RunStatement(ctx context.Context, statement Statement) (Result, error)
	// RunBatch runs statements in one transaction and returns one Result per statement, in
	// order. The first failure rolls back the batch and comes back as a *QueryError.
	RunBatch(ctx context.Context, statements []Statement) ([]Result, error)
}
