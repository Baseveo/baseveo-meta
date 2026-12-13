package catalog

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Postgres reads the catalog of the database behind pool.
type Postgres struct {
	pool *pgxpool.Pool
}

// NewPostgres returns a Reader over pool.
func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

// Relation kinds listed: tables, partitioned tables, views, materialized views, foreign tables.
const relationKinds = "('r', 'p', 'v', 'm', 'f')"

const schemasQuery = `
SELECT nspname FROM pg_namespace
WHERE nspname <> 'information_schema' AND nspname NOT LIKE 'pg\_%'
ORDER BY nspname`

const tablesQuery = `
SELECT c.relname,
       CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized_view' WHEN 'f' THEN 'foreign_table' ELSE 'table' END,
       c.relrowsecurity,
       CASE WHEN c.reltuples < 0 THEN NULL ELSE c.reltuples::bigint END,
       coalesce((
           SELECT array_agg(a.attname ORDER BY key.position)
           FROM pg_index i
           CROSS JOIN LATERAL unnest(i.indkey::int2[]) WITH ORDINALITY AS key(attnum, position)
           JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = key.attnum
           WHERE i.indrelid = c.oid AND i.indisprimary
       ), '{}')
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relkind IN ` + relationKinds + `
ORDER BY c.relname`

const columnsQuery = `
SELECT c.relname, a.attname, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
       CASE WHEN a.attgenerated = '' THEN pg_get_expr(d.adbin, d.adrelid) END,
       a.attidentity <> '', a.attgenerated <> ''
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE n.nspname = $1 AND c.relkind IN ` + relationKinds + ` AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY c.relname, a.attnum`

// foreignKeysQuery lists the foreign keys of the schema's tables, columns in key order.
const foreignKeysQuery = `
SELECT c.relname, k.conname, rn.nspname, r.relname,
       array(SELECT a.attname FROM unnest(k.conkey) WITH ORDINALITY AS key(attnum, position)
             JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = key.attnum ORDER BY key.position)::text[],
       array(SELECT a.attname FROM unnest(k.confkey) WITH ORDINALITY AS key(attnum, position)
             JOIN pg_attribute a ON a.attrelid = k.confrelid AND a.attnum = key.attnum ORDER BY key.position)::text[],
       k.confupdtype::text, k.confdeltype::text
FROM pg_constraint k
JOIN pg_class c ON c.oid = k.conrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_class r ON r.oid = k.confrelid
JOIN pg_namespace rn ON rn.oid = r.relnamespace
WHERE k.contype = 'f' AND n.nspname = $1
ORDER BY c.relname, k.conname`

// uniqueConstraintsQuery lists the unique constraints of the schema's tables, columns in key order.
const uniqueConstraintsQuery = `
SELECT c.relname, k.conname,
       array(SELECT a.attname FROM unnest(k.conkey) WITH ORDINALITY AS key(attnum, position)
             JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = key.attnum ORDER BY key.position)::text[]
FROM pg_constraint k
JOIN pg_class c ON c.oid = k.conrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE k.contype = 'u' AND n.nspname = $1
ORDER BY c.relname, k.conname`

// checkConstraintsQuery reads the expression itself rather than pg_get_constraintdef, which
// wraps it in CHECK (...) and may add NO INHERIT or NOT VALID.
const checkConstraintsQuery = `
SELECT c.relname, k.conname, pg_get_expr(k.conbin, k.conrelid)
FROM pg_constraint k
JOIN pg_class c ON c.oid = k.conrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE k.contype = 'c' AND n.nspname = $1
ORDER BY c.relname, k.conname`

// constraintsQuery lists the constraints of the schema's tables. NOT NULL constraints are left
// out: the columns say it. So are constraint triggers.
const constraintsQuery = `
SELECT c.relname, k.conname,
       CASE k.contype WHEN 'p' THEN 'primary_key' WHEN 'f' THEN 'foreign_key' WHEN 'u' THEN 'unique' WHEN 'c' THEN 'check' ELSE 'exclusion' END,
       pg_get_constraintdef(k.oid)
FROM pg_constraint k
JOIN pg_class c ON c.oid = k.conrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE k.contype IN ('p', 'f', 'u', 'c', 'x') AND n.nspname = $1
ORDER BY c.relname, k.conname`

// realtimeTablesQuery lists the schema's tables that baseveo-realtime broadcasts; none when the
// publication does not exist.
const realtimeTablesQuery = `
SELECT tablename FROM pg_publication_tables
WHERE pubname = 'baseveo_realtime' AND schemaname = $1`

// policiesQuery reads pg_policy rather than the pg_policies view, to get the roles as an array
// and "public" for a policy that applies to every role.
const policiesQuery = `
SELECT c.relname, p.polname,
       CASE p.polcmd WHEN 'r' THEN 'SELECT' WHEN 'a' THEN 'INSERT' WHEN 'w' THEN 'UPDATE' WHEN 'd' THEN 'DELETE' ELSE 'ALL' END,
       p.polpermissive,
       CASE WHEN p.polroles = '{0}' THEN ARRAY['public']::text[]
            ELSE coalesce((SELECT array_agg(r.rolname::text ORDER BY r.rolname) FROM pg_roles r WHERE r.oid = ANY (p.polroles)), '{}')
       END,
       pg_get_expr(p.polqual, p.polrelid),
       pg_get_expr(p.polwithcheck, p.polrelid)
FROM pg_policy p
JOIN pg_class c ON c.oid = p.polrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1
ORDER BY c.relname, p.polname`

// Schemas implements Reader.
func (postgres *Postgres) Schemas(ctx context.Context) ([]string, error) {
	rows, err := postgres.pool.Query(ctx, schemasQuery)
	if err != nil {
		return nil, fmt.Errorf("query schemas: %w", err)
	}
	schemas, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read schemas: %w", err)
	}
	return schemas, nil
}

// Tables implements Reader. The catalog queries run in one read-only transaction, so a table
// created in between cannot appear without its columns.
func (postgres *Postgres) Tables(ctx context.Context, schema string) ([]Table, error) {
	var tables []Table
	err := pgx.BeginTxFunc(ctx, postgres.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(transaction pgx.Tx) error {
		if err := requireSchema(ctx, transaction, schema); err != nil {
			return err
		}

		var err error
		tables, err = readTables(ctx, transaction, schema)
		if err != nil {
			return err
		}
		byName := make(map[string]*Table, len(tables))
		for index := range tables {
			byName[tables[index].Name] = &tables[index]
		}
		for _, add := range []func(context.Context, pgx.Tx, string, map[string]*Table) error{
			addColumns, addForeignKeys, addUniqueConstraints, addCheckConstraints, markRealtime,
			// Last: it changes the search_path of the transaction.
			addConstraints,
		} {
			if err := add(ctx, transaction, schema, byName); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tables, nil
}

// Policies implements Reader.
func (postgres *Postgres) Policies(ctx context.Context, schema string) ([]Policy, error) {
	var policies []Policy
	err := pgx.BeginTxFunc(ctx, postgres.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(transaction pgx.Tx) error {
		if err := requireSchema(ctx, transaction, schema); err != nil {
			return err
		}
		rows, err := transaction.Query(ctx, policiesQuery, schema)
		if err != nil {
			return fmt.Errorf("query policies: %w", err)
		}
		policies, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Policy, error) {
			var policy Policy
			err := row.Scan(&policy.Table, &policy.Name, &policy.Command, &policy.Permissive, &policy.Roles, &policy.Using, &policy.WithCheck)
			return policy, err
		})
		if err != nil {
			return fmt.Errorf("read policies: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return policies, nil
}

// requireSchema fails with ErrSchemaNotFound when schema does not exist.
func requireSchema(ctx context.Context, transaction pgx.Tx, schema string) error {
	var exists bool
	if err := transaction.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)", schema).Scan(&exists); err != nil {
		return fmt.Errorf("look up schema: %w", err)
	}
	if !exists {
		return ErrSchemaNotFound
	}
	return nil
}

func readTables(ctx context.Context, transaction pgx.Tx, schema string) ([]Table, error) {
	rows, err := transaction.Query(ctx, tablesQuery, schema)
	if err != nil {
		return nil, fmt.Errorf("query tables: %w", err)
	}
	tables, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Table, error) {
		table := Table{
			Columns: []Column{}, ForeignKeys: []ForeignKey{},
			UniqueConstraints: []UniqueConstraint{}, CheckConstraints: []CheckConstraint{},
			Constraints: []Constraint{},
		}
		err := row.Scan(&table.Name, &table.Kind, &table.RowLevelSecurity, &table.EstimatedRows, &table.PrimaryKey)
		return table, err
	})
	if err != nil {
		return nil, fmt.Errorf("read tables: %w", err)
	}
	return tables, nil
}

func addColumns(ctx context.Context, transaction pgx.Tx, schema string, byName map[string]*Table) error {
	rows, err := transaction.Query(ctx, columnsQuery, schema)
	if err != nil {
		return fmt.Errorf("query columns: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tableName string
		var column Column
		if err := rows.Scan(&tableName, &column.Name, &column.Type, &column.Nullable, &column.Default, &column.Identity, &column.Generated); err != nil {
			return fmt.Errorf("read column: %w", err)
		}
		if table, found := byName[tableName]; found {
			table.Columns = append(table.Columns, column)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read columns: %w", err)
	}
	return nil
}

func addForeignKeys(ctx context.Context, transaction pgx.Tx, schema string, byName map[string]*Table) error {
	rows, err := transaction.Query(ctx, foreignKeysQuery, schema)
	if err != nil {
		return fmt.Errorf("query foreign keys: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tableName string
		var key ForeignKey
		var onUpdate, onDelete string
		if err := rows.Scan(&tableName, &key.Name, &key.ReferencedSchema, &key.ReferencedTable, &key.Columns, &key.ReferencedColumns, &onUpdate, &onDelete); err != nil {
			return fmt.Errorf("read foreign key: %w", err)
		}
		if key.OnUpdate, err = keyAction(onUpdate); err != nil {
			return fmt.Errorf("read foreign key %s: %w", key.Name, err)
		}
		if key.OnDelete, err = keyAction(onDelete); err != nil {
			return fmt.Errorf("read foreign key %s: %w", key.Name, err)
		}
		if table, found := byName[tableName]; found {
			table.ForeignKeys = append(table.ForeignKeys, key)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read foreign keys: %w", err)
	}
	return nil
}

// keyAction names the action of a foreign key from its code in pg_constraint.
func keyAction(code string) (string, error) {
	switch code {
	case "a":
		return "no action", nil
	case "r":
		return "restrict", nil
	case "c":
		return "cascade", nil
	case "n":
		return "set null", nil
	case "d":
		return "set default", nil
	}
	return "", fmt.Errorf("unknown action %q", code)
}

func addUniqueConstraints(ctx context.Context, transaction pgx.Tx, schema string, byName map[string]*Table) error {
	rows, err := transaction.Query(ctx, uniqueConstraintsQuery, schema)
	if err != nil {
		return fmt.Errorf("query unique constraints: %w", err)
	}
	var tableName string
	var constraint UniqueConstraint
	_, err = pgx.ForEachRow(rows, []any{&tableName, &constraint.Name, &constraint.Columns}, func() error {
		if table, found := byName[tableName]; found {
			table.UniqueConstraints = append(table.UniqueConstraints, constraint)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read unique constraints: %w", err)
	}
	return nil
}

func addCheckConstraints(ctx context.Context, transaction pgx.Tx, schema string, byName map[string]*Table) error {
	rows, err := transaction.Query(ctx, checkConstraintsQuery, schema)
	if err != nil {
		return fmt.Errorf("query check constraints: %w", err)
	}
	var tableName string
	var constraint CheckConstraint
	_, err = pgx.ForEachRow(rows, []any{&tableName, &constraint.Name, &constraint.Expression}, func() error {
		if table, found := byName[tableName]; found {
			table.CheckConstraints = append(table.CheckConstraints, constraint)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read check constraints: %w", err)
	}
	return nil
}

// addConstraints empties the search_path first: Postgres only writes the schema of a name that
// the search_path does not reach, and a definition must mean the same wherever it runs.
func addConstraints(ctx context.Context, transaction pgx.Tx, schema string, byName map[string]*Table) error {
	if _, err := transaction.Exec(ctx, "SET LOCAL search_path = ''"); err != nil {
		return fmt.Errorf("empty the search_path: %w", err)
	}
	rows, err := transaction.Query(ctx, constraintsQuery, schema)
	if err != nil {
		return fmt.Errorf("query constraints: %w", err)
	}
	var tableName string
	var constraint Constraint
	_, err = pgx.ForEachRow(rows, []any{&tableName, &constraint.Name, &constraint.Type, &constraint.Definition}, func() error {
		if table, found := byName[tableName]; found {
			table.Constraints = append(table.Constraints, constraint)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read constraints: %w", err)
	}
	return nil
}

func markRealtime(ctx context.Context, transaction pgx.Tx, schema string, byName map[string]*Table) error {
	rows, err := transaction.Query(ctx, realtimeTablesQuery, schema)
	if err != nil {
		return fmt.Errorf("query realtime tables: %w", err)
	}
	var tableName string
	_, err = pgx.ForEachRow(rows, []any{&tableName}, func() error {
		if table, found := byName[tableName]; found {
			table.Realtime = true
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read realtime tables: %w", err)
	}
	return nil
}
