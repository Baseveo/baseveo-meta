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
	// Truncated is true when the statement returned more rows than the limit.
	Truncated bool `json:"truncated"`
}

// QueryError is an error Postgres reported for the script, such as a syntax error.
type QueryError struct {
	Code string `json:"code"`
	// Reason is the condition name of Code, such as unique_violation (decision 0016).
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

// ErrEmptyScript reports a script with nothing to run.
var ErrEmptyScript = errors.New("empty script")

// Runner runs SQL scripts.
type Runner interface {
	// Run runs every statement of script and returns one Result per statement. A failing
	// statement stops the script and comes back as a *QueryError.
	Run(ctx context.Context, script string) ([]Result, error)
}
