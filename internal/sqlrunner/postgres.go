package sqlrunner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/baseveo/baseveo-go/pgcondition"
)

const (
	// slotWait is how long a query waits for one of the others to end before it is refused:
	// enough for the short queries a Studio page sends together.
	slotWait = 2 * time.Second
	// maxMessageBytes caps one message from Postgres, in practice one row. The driver reads a
	// whole row in memory before the result limits can drop it, and a row can reach 1 GB.
	maxMessageBytes = 64 << 20
	// valueOverheadBytes is what a value costs in memory besides its text, so that a million
	// empty values do not count for nothing.
	valueOverheadBytes = 32
)

// Limits bound what queries can use.
type Limits struct {
	// StatementTimeout is after how long Postgres cancels a statement.
	StatementTimeout time.Duration
	// QueryTimeout is after how long a whole request is stopped, connection included, however
	// many statements it holds.
	QueryTimeout time.Duration
	// MaxRows is the most rows each result keeps.
	MaxRows int
	// MaxResultBytes is the most bytes the values of all the results of a request take together,
	// each value counted with valueOverheadBytes more.
	MaxResultBytes int
	// MaxConcurrent is the most requests that run at once, and so the most connections open.
	MaxConcurrent int
}

// Postgres runs scripts on a database, each on a connection of its own.
type Postgres struct {
	config *pgx.ConnConfig
	limits Limits
	// slots holds one element per open connection.
	slots chan struct{}
}

// NewPostgres returns a Runner for the database at databaseURL. Unqualified names resolve in
// schema.
func NewPostgres(databaseURL, schema string, limits Limits) (*Postgres, error) {
	config, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	// The default search_path starts with "$user": with a database user named like an internal
	// schema (baseveo), CREATE TABLE todos would land there, out of the API's reach.
	config.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
	config.RuntimeParams["statement_timeout"] = strconv.FormatInt(limits.StatementTimeout.Milliseconds(), 10)
	config.RuntimeParams["application_name"] = "baseveo-meta"
	return &Postgres{config: config, limits: limits, slots: make(chan struct{}, limits.MaxConcurrent)}, nil
}

// Run implements Runner. The script goes in one simple-protocol message, so Postgres runs its
// statements in one implicit transaction unless it holds its own BEGIN and COMMIT.
func (postgres *Postgres) Run(ctx context.Context, script string) ([]Result, error) {
	if strings.TrimSpace(script) == "" {
		return nil, ErrEmptyScript
	}
	return postgres.onConnection(ctx, func(ctx context.Context, connection *pgx.Conn, budget *budget) ([]Result, error) {
		results, err := budget.read(connection, connection.PgConn().Exec(ctx, script))
		if err != nil {
			return nil, err
		}
		return nameTypes(ctx, connection, results), nil
	})
}

// RunStatement implements Runner. Postgres gives a lone extended-protocol statement its own
// transaction, so no BEGIN is needed.
func (postgres *Postgres) RunStatement(ctx context.Context, statement Statement) (Result, error) {
	results, err := postgres.onConnection(ctx, func(ctx context.Context, connection *pgx.Conn, budget *budget) ([]Result, error) {
		result, err := budget.execute(ctx, connection, statement)
		if err != nil {
			return nil, err
		}
		return nameTypes(ctx, connection, []typedResult{result}), nil
	})
	if err != nil {
		return Result{}, err
	}
	return results[0], nil
}

// RunBatch implements Runner.
func (postgres *Postgres) RunBatch(ctx context.Context, statements []Statement) ([]Result, error) {
	var failed *int
	results, err := postgres.onConnection(ctx, func(ctx context.Context, connection *pgx.Conn, budget *budget) ([]Result, error) {
		if err := control(ctx, connection, "BEGIN"); err != nil {
			return nil, err
		}
		results := make([]typedResult, 0, len(statements))
		for index, statement := range statements {
			result, err := budget.execute(ctx, connection, statement)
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
		return nameTypes(ctx, connection, results), nil
	})
	var queryError *QueryError
	if errors.As(err, &queryError) {
		queryError.Statement = failed
	}
	return results, err
}

// budget is what the results of one request may still hold.
type budget struct {
	maxRows int
	bytes   int
}

// execute sends statement through the extended protocol, which keeps its values out of the SQL
// text and refuses more than one statement. The values carry no type, so Postgres infers it from
// the query; they are sent, and the result comes back, as text.
func (budget *budget) execute(ctx context.Context, connection *pgx.Conn, statement Statement) (typedResult, error) {
	values := make([][]byte, len(statement.Params))
	for index, param := range statement.Params {
		if param != nil {
			values[index] = []byte(*param)
		}
	}
	return budget.readOne(connection, connection.PgConn().ExecParams(ctx, statement.Query, values, nil, nil, nil))
}

// control runs a transaction command, whose result holds nothing to return.
func control(ctx context.Context, connection *pgx.Conn, command string) error {
	_, err := connection.PgConn().Exec(ctx, command).ReadAll()
	return err
}

// takeSlot reserves one of the connections, and returns ErrTooManyQueries when none is released
// within slotWait.
func (postgres *Postgres) takeSlot(ctx context.Context) error {
	select {
	case postgres.slots <- struct{}{}:
		return nil
	default:
	}
	timer := time.NewTimer(slotWait)
	defer timer.Stop()
	select {
	case postgres.slots <- struct{}{}:
		return nil
	case <-timer.C:
		return ErrTooManyQueries
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrCancelled, ctx.Err())
	}
}

// closeAndRelease closes the connection, then frees its slot. An interrupted query leaves the
// driver cancelling it in the background: the slot waits for the end of it, without holding the
// answer back, so that slots count the connections Postgres really has.
func (postgres *Postgres) closeAndRelease(ctx context.Context, connection *pgx.Conn) {
	// Closing only ends this session; there is nothing to report.
	_ = connection.Close(context.WithoutCancel(ctx)) //nolint:errcheck // see comment above
	go func() {
		<-connection.PgConn().CleanupDone()
		<-postgres.slots
	}()
}

// onConnection calls run with a fresh connection, closed afterwards, and translates its error.
// Nothing a script or a statement changes in its session (SET, an open transaction, temporary
// tables) can then reach the next one. The context it gives run ends with QueryTimeout.
func (postgres *Postgres) onConnection(ctx context.Context, run func(context.Context, *pgx.Conn, *budget) ([]Result, error)) ([]Result, error) {
	if err := postgres.takeSlot(ctx); err != nil {
		return nil, err
	}
	queryContext, cancel := context.WithTimeout(ctx, postgres.limits.QueryTimeout)
	defer cancel()
	connection, err := pgx.ConnectConfig(queryContext, postgres.config)
	if err != nil {
		<-postgres.slots
		return nil, translate(ctx, queryContext, fmt.Errorf("connect: %w", err))
	}
	defer postgres.closeAndRelease(ctx, connection)
	connection.PgConn().Frontend().SetMaxBodyLen(maxMessageBytes)

	results, err := run(queryContext, connection, &budget{maxRows: postgres.limits.MaxRows, bytes: postgres.limits.MaxResultBytes})
	if err != nil {
		return nil, translate(ctx, queryContext, err)
	}
	return results, nil
}

// translate gives the error of a request its cause. When a context ends, pgx sends Postgres a
// cancel request, which stops the script at once and can be answered with the same error as a
// statement timeout: the contexts tell the caller going away from the time running out.
func translate(callerContext, queryContext context.Context, err error) error {
	if callerContext.Err() != nil {
		return fmt.Errorf("%w: %w", ErrCancelled, callerContext.Err())
	}
	if queryContext.Err() != nil {
		return fmt.Errorf("%w: %w", ErrQueryTimeout, queryContext.Err())
	}
	var tooLong *pgproto3.ExceededMaxBodyLenErr
	if errors.As(err, &tooLong) {
		return fmt.Errorf("%w: %w", ErrRowTooLarge, err)
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		return &QueryError{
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
	return fmt.Errorf("run script: %w", err)
}

// typedResult is a result with the type OID of each of its columns, in the same order.
type typedResult struct {
	result      Result
	columnTypes []uint32
}

func (budget *budget) read(connection *pgx.Conn, reader *pgconn.MultiResultReader) ([]typedResult, error) {
	results := []typedResult{}
	for reader.NextResult() {
		result, err := budget.readOne(connection, reader.ResultReader())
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

func (budget *budget) readOne(connection *pgx.Conn, reader *pgconn.ResultReader) (typedResult, error) {
	result := Result{Columns: []Column{}, Rows: [][]*string{}}
	columnTypes := []uint32{}
	for _, field := range reader.FieldDescriptions() {
		result.Columns = append(result.Columns, Column{Name: field.Name, Type: typeName(connection, field.DataTypeOID)})
		columnTypes = append(columnTypes, field.DataTypeOID)
	}
	for reader.NextRow() {
		if result.Truncated {
			// Keep reading so the statement completes, but stop holding rows in memory.
			continue
		}
		size := 0
		for _, value := range reader.Values() {
			size += len(value) + valueOverheadBytes
		}
		switch {
		case len(result.Rows) == budget.maxRows:
			result.Truncated, result.TruncatedBy = true, TruncatedByRows
			continue
		case size > budget.bytes:
			result.Truncated, result.TruncatedBy = true, TruncatedByBytes
			continue
		}
		budget.bytes -= size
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

// nameTypes returns the results, naming the column types the driver does not know. Postgres
// describes a domain column by its base type, but an array of a domain by the array type of the
// domain: an array of a domain over numeric then becomes _numeric, so that a client reads its
// values as exact numbers. It runs once the results are read, as the connection answers one query
// at a time.
//
// The statements have succeeded and may be committed by then: a type that cannot be resolved
// keeps its OID, as an error would wrongly tell that they failed.
func nameTypes(ctx context.Context, connection *pgx.Conn, typed []typedResult) []Result {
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
					slog.WarnContext(ctx, "column type not resolved", "oid", oid, "error", err)
					resolvedOID = oid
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
	return results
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
