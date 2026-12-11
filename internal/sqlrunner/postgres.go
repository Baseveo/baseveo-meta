package sqlrunner

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/baseveo/baseveo-go/pgcondition"
)

// Postgres runs scripts on a database, each on a connection of its own.
type Postgres struct {
	config  *pgx.ConnConfig
	maxRows int
}

// NewPostgres returns a Runner for the database at databaseURL. Unqualified names resolve in
// schema. Each statement is cancelled after statementTimeout, and each result keeps at most
// maxRows rows.
func NewPostgres(databaseURL, schema string, statementTimeout time.Duration, maxRows int) (*Postgres, error) {
	config, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	// The default search_path starts with "$user": with a database user named like an internal
	// schema (baseveo), CREATE TABLE todos would land there, out of the API's reach.
	config.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
	config.RuntimeParams["statement_timeout"] = strconv.FormatInt(statementTimeout.Milliseconds(), 10)
	config.RuntimeParams["application_name"] = "baseveo-meta"
	return &Postgres{config: config, maxRows: maxRows}, nil
}

// Run implements Runner. A fresh connection per script means nothing the script changes in
// its session (SET, an open transaction, temporary tables) can reach the next script. The
// script goes in one simple-protocol message, so Postgres runs its statements in one implicit
// transaction unless it holds its own BEGIN and COMMIT.
func (postgres *Postgres) Run(ctx context.Context, script string) ([]Result, error) {
	if strings.TrimSpace(script) == "" {
		return nil, ErrEmptyScript
	}

	connection, err := pgx.ConnectConfig(ctx, postgres.config)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer func() {
		// Closing only ends this script's session; there is nothing left to report.
		_ = connection.Close(context.WithoutCancel(ctx)) //nolint:errcheck // see comment above
	}()

	results, err := postgres.read(connection, connection.PgConn().Exec(ctx, script))
	if err != nil && ctx.Err() != nil {
		// When ctx ends, pgx sends Postgres a cancel request, which stops the script at once and
		// is answered with the same error as a timeout: the cause is the caller going away.
		return nil, fmt.Errorf("%w: %w", ErrCancelled, ctx.Err())
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		return nil, &QueryError{
			Code:       postgresError.Code,
			Reason:     pgcondition.Name(postgresError.Code),
			Message:    postgresError.Message,
			Detail:     postgresError.Detail,
			Hint:       postgresError.Hint,
			Table:      postgresError.TableName,
			Column:     postgresError.ColumnName,
			Constraint: postgresError.ConstraintName,
			Position:   postgresError.Position,
		}
	}
	if err != nil {
		return nil, fmt.Errorf("run script: %w", err)
	}
	return results, nil
}

func (postgres *Postgres) read(connection *pgx.Conn, reader *pgconn.MultiResultReader) ([]Result, error) {
	results := []Result{}
	for reader.NextResult() {
		result, err := postgres.readOne(connection, reader.ResultReader())
		if err != nil {
			// Close drains what is left; the statement error is the one worth reporting.
			_ = reader.Close() //nolint:errcheck // see comment above
			return nil, err
		}
		results = append(results, result)
	}
	if err := reader.Close(); err != nil {
		return nil, err
	}
	return results, nil
}

func (postgres *Postgres) readOne(connection *pgx.Conn, reader *pgconn.ResultReader) (Result, error) {
	result := Result{Columns: []Column{}, Rows: [][]*string{}}
	for _, field := range reader.FieldDescriptions() {
		result.Columns = append(result.Columns, Column{Name: field.Name, Type: typeName(connection, field.DataTypeOID)})
	}
	for reader.NextRow() {
		if len(result.Rows) == postgres.maxRows {
			// Keep reading so the statement completes, but stop holding rows in memory.
			result.Truncated = true
			continue
		}
		// The simple protocol sends values as text; the buffers are reused for the next row.
		row := make([]*string, len(reader.Values()))
		for index, value := range reader.Values() {
			if value != nil {
				text := string(value)
				row[index] = &text
			}
		}
		result.Rows = append(result.Rows, row)
	}
	tag, err := reader.Close()
	if err != nil {
		return Result{}, err
	}
	result.Command = tag.String()
	return result, nil
}

// typeName names built-in types; types the driver does not know, such as enums, keep their OID.
func typeName(connection *pgx.Conn, oid uint32) string {
	if dataType, found := connection.TypeMap().TypeForOID(oid); found {
		return dataType.Name
	}
	return "oid " + strconv.FormatUint(uint64(oid), 10)
}
