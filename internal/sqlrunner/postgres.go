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

// Run implements Runner. The script goes in one simple-protocol message, so Postgres runs its
// statements in one implicit transaction unless it holds its own BEGIN and COMMIT.
func (postgres *Postgres) Run(ctx context.Context, script string) ([]Result, error) {
	if strings.TrimSpace(script) == "" {
		return nil, ErrEmptyScript
	}
	return postgres.onConnection(ctx, func(connection *pgx.Conn) ([]Result, error) {
		results, err := postgres.read(connection, connection.PgConn().Exec(ctx, script))
		if err != nil {
			return nil, err
		}
		return nameTypes(ctx, connection, results)
	})
}

// RunStatement implements Runner. Postgres gives a lone extended-protocol statement its own
// transaction, so no BEGIN is needed.
func (postgres *Postgres) RunStatement(ctx context.Context, statement Statement) (Result, error) {
	results, err := postgres.onConnection(ctx, func(connection *pgx.Conn) ([]Result, error) {
		result, err := postgres.execute(ctx, connection, statement)
		if err != nil {
			return nil, err
		}
		return nameTypes(ctx, connection, []typedResult{result})
	})
	if err != nil {
		return Result{}, err
	}
	return results[0], nil
}

// RunBatch implements Runner.
func (postgres *Postgres) RunBatch(ctx context.Context, statements []Statement) ([]Result, error) {
	var failed *int
	results, err := postgres.onConnection(ctx, func(connection *pgx.Conn) ([]Result, error) {
		if err := control(ctx, connection, "BEGIN"); err != nil {
			return nil, err
		}
		results := make([]typedResult, 0, len(statements))
		for index, statement := range statements {
			result, err := postgres.execute(ctx, connection, statement)
			if err != nil {
				failed = &index
				// Closing the connection would roll back too, but only after the answer: a retry
				// could then wait on the locks of this batch. The statement error is the one worth
				// reporting.
				_ = control(ctx, connection, "ROLLBACK") //nolint:errcheck // see comment above
				return nil, err
			}
			results = append(results, result)
		}
		if err := control(ctx, connection, "COMMIT"); err != nil {
			return nil, err
		}
		return nameTypes(ctx, connection, results)
	})
	var queryError *QueryError
	if errors.As(err, &queryError) {
		queryError.Statement = failed
	}
	return results, err
}

// execute sends statement through the extended protocol, which keeps its values out of the SQL
// text and refuses more than one statement. The values carry no type, so Postgres infers it from
// the query; they are sent, and the result comes back, as text.
func (postgres *Postgres) execute(ctx context.Context, connection *pgx.Conn, statement Statement) (typedResult, error) {
	values := make([][]byte, len(statement.Params))
	for index, param := range statement.Params {
		if param != nil {
			values[index] = []byte(*param)
		}
	}
	return postgres.readOne(connection, connection.PgConn().ExecParams(ctx, statement.Query, values, nil, nil, nil))
}

// control runs a transaction command, whose result holds nothing to return.
func control(ctx context.Context, connection *pgx.Conn, command string) error {
	_, err := connection.PgConn().Exec(ctx, command).ReadAll()
	return err
}

// onConnection calls run with a fresh connection, closed afterwards, and translates its error.
// Nothing a script or a statement changes in its session (SET, an open transaction, temporary
// tables) can then reach the next one.
func (postgres *Postgres) onConnection(ctx context.Context, run func(*pgx.Conn) ([]Result, error)) ([]Result, error) {
	connection, err := pgx.ConnectConfig(ctx, postgres.config)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer func() {
		// Closing only ends this session; there is nothing left to report.
		_ = connection.Close(context.WithoutCancel(ctx)) //nolint:errcheck // see comment above
	}()

	results, err := run(connection)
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

// typedResult is a result with the type OID of each of its columns, in the same order.
type typedResult struct {
	result      Result
	columnTypes []uint32
}

func (postgres *Postgres) read(connection *pgx.Conn, reader *pgconn.MultiResultReader) ([]typedResult, error) {
	results := []typedResult{}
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

func (postgres *Postgres) readOne(connection *pgx.Conn, reader *pgconn.ResultReader) (typedResult, error) {
	result := Result{Columns: []Column{}, Rows: [][]*string{}}
	columnTypes := []uint32{}
	for _, field := range reader.FieldDescriptions() {
		result.Columns = append(result.Columns, Column{Name: field.Name, Type: typeName(connection, field.DataTypeOID)})
		columnTypes = append(columnTypes, field.DataTypeOID)
	}
	for reader.NextRow() {
		if len(result.Rows) == postgres.maxRows {
			// Keep reading so the statement completes, but stop holding rows in memory.
			result.Truncated = true
			continue
		}
		// Both protocols send values as text here; the buffers are reused for the next row.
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
		return typedResult{}, err
	}
	result.Command = tag.String()
	return typedResult{result: result, columnTypes: columnTypes}, nil
}

// nameTypes returns the results, naming the column types the driver does not know. Postgres describes a domain column by its base type, but an array of a domain by
// the array type of the domain: an array of a domain over numeric then becomes _numeric, so
// that a client reads its values as exact numbers. It runs once the results are read, as the
// connection answers one query at a time.
func nameTypes(ctx context.Context, connection *pgx.Conn, typed []typedResult) ([]Result, error) {
	names := map[uint32]string{}
	results := make([]Result, 0, len(typed))
	for _, current := range typed {
		result := current.result
		for columnIndex, oid := range current.columnTypes {
			if _, known := connection.TypeMap().TypeForOID(oid); known {
				continue
			}
			name, resolved := names[oid]
			if !resolved {
				resolvedOID, err := withoutDomains(ctx, connection, oid)
				if err != nil {
					return nil, err
				}
				name = typeName(connection, resolvedOID)
				if _, known := connection.TypeMap().TypeForOID(resolvedOID); !known {
					name = typeName(connection, oid)
				}
				names[oid] = name
			}
			result.Columns[columnIndex].Type = name
		}
		results = append(results, result)
	}
	return results, nil
}

// withoutDomains gives the type oid stands for once its domains are replaced by their base
// types: the base type of a domain, or the array of the base type for an array of a domain.
// Any other type is oid itself.
func withoutDomains(ctx context.Context, connection *pgx.Conn, oid uint32) (uint32, error) {
	var resolved uint32
	err := connection.QueryRow(ctx, `
		WITH RECURSIVE chain(type_oid, is_array, depth) AS (
		    SELECT CASE WHEN typcategory = 'A' AND typelem <> 0 THEN typelem ELSE oid END,
		           typcategory = 'A' AND typelem <> 0,
		           0
		    FROM pg_catalog.pg_type
		    WHERE oid = $1
		    UNION ALL
		    SELECT domain_type.typbasetype, chain.is_array, chain.depth + 1
		    FROM chain
		    JOIN pg_catalog.pg_type AS domain_type ON domain_type.oid = chain.type_oid
		    WHERE domain_type.typtype = 'd'
		)
		SELECT coalesce(CASE WHEN chain.is_array THEN nullif(base_type.typarray, 0) ELSE base_type.oid END, $1::oid)
		FROM (SELECT * FROM chain ORDER BY depth DESC LIMIT 1) AS chain
		JOIN pg_catalog.pg_type AS base_type ON base_type.oid = chain.type_oid`,
		oid,
	).Scan(&resolved)
	if err != nil {
		return 0, fmt.Errorf("resolve column type: %w", err)
	}
	return resolved, nil
}

// typeName names built-in types; types the driver does not know, such as enums, keep their OID.
func typeName(connection *pgx.Conn, oid uint32) string {
	if dataType, found := connection.TypeMap().TypeForOID(oid); found {
		return dataType.Name
	}
	return "oid " + strconv.FormatUint(uint64(oid), 10)
}
