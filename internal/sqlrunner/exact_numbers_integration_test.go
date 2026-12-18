//go:build integration

package sqlrunner_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/sqlrunner"
)

// exactNumbersFixture holds every kind of exact number, read through a table, a view and aliases.
const exactNumbersFixture = `
	DROP SCHEMA IF EXISTS exact_numbers CASCADE;
	CREATE SCHEMA exact_numbers;
	CREATE DOMAIN exact_numbers.money_amount AS numeric(14,2);
	CREATE DOMAIN exact_numbers.amount_list AS numeric[];
	CREATE DOMAIN exact_numbers.key_value AS bigint;
	CREATE TABLE exact_numbers.payments (
		id bigint PRIMARY KEY,
		amount numeric(14,2),
		splits numeric[],
		price exact_numbers.money_amount,
		totals exact_numbers.amount_list,
		prices exact_numbers.money_amount[],
		keys exact_numbers.key_value[],
		ratio double precision,
		quantity integer,
		data jsonb
	);
	INSERT INTO exact_numbers.payments VALUES
		(-9223372036854775808, 19.90, '{1.50,NULL}', 19.90, '{2.00,NULL}', '{0.10,NULL}', '{9007199254740993,NULL}', 0.5, 3, '{"cost": 12.345678901234567890}'),
		(9223372036854775807, 1000.00, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL);
	CREATE VIEW exact_numbers.payment_amounts AS SELECT id AS key, price AS charged FROM exact_numbers.payments`

func TestExactNumbersComeBackWithTheirDigitsAndTheirType(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	_, err := runner.Run(context.Background(), exactNumbersFixture)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := runner.Run(context.Background(), "DROP SCHEMA exact_numbers CASCADE")
		require.NoError(t, err)
	})

	results, err := runner.Run(context.Background(), `
		SELECT id, amount AS total, splits, price, totals, prices, keys, ratio, quantity, data
		FROM exact_numbers.payments ORDER BY id;
		SELECT key, charged FROM exact_numbers.payment_amounts ORDER BY key`)

	require.NoError(t, err)
	assert.Equal(t, []sqlrunner.Column{
		{Name: "id", Type: "int8"}, {Name: "total", Type: "numeric"}, {Name: "splits", Type: "_numeric"}, {Name: "price", Type: "numeric"},
		{Name: "totals", Type: "_numeric"}, {Name: "prices", Type: "_numeric"}, {Name: "keys", Type: "_int8"}, {Name: "ratio", Type: "float8"},
		{Name: "quantity", Type: "int4"}, {Name: "data", Type: "jsonb"},
	}, results[0].Columns)
	assert.Equal(t, [][]*string{
		{
			text("-9223372036854775808"), text("19.90"), text("{1.50,NULL}"), text("19.90"), text("{2.00,NULL}"), text("{0.10,NULL}"),
			text("{9007199254740993,NULL}"), text("0.5"), text("3"), text(`{"cost": 12.345678901234567890}`),
		},
		{text("9223372036854775807"), text("1000.00"), nil, nil, nil, nil, nil, nil, nil, nil},
	}, results[0].Rows)
	assert.Equal(t, []sqlrunner.Column{{Name: "key", Type: "int8"}, {Name: "charged", Type: "numeric"}}, results[1].Columns)
	assert.Equal(t, [][]*string{{text("-9223372036854775808"), text("19.90")}, {text("9223372036854775807"), nil}}, results[1].Rows)
}

func TestTheTypeOfADomainArrayIsNamedInAStatementAndABatch(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	_, err := runner.Run(context.Background(), exactNumbersFixture)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := runner.Run(context.Background(), "DROP SCHEMA exact_numbers CASCADE")
		require.NoError(t, err)
	})
	query := sqlrunner.Statement{Query: "SELECT prices FROM exact_numbers.payments WHERE id = $1", Params: []*string{text("-9223372036854775808")}}

	single, err := runner.RunStatement(context.Background(), query)
	require.NoError(t, err)
	batch, err := runner.RunBatch(context.Background(), []sqlrunner.Statement{query})
	require.NoError(t, err)

	assert.Equal(t, []sqlrunner.Column{{Name: "prices", Type: "_numeric"}}, single.Columns)
	assert.Equal(t, []sqlrunner.Column{{Name: "prices", Type: "_numeric"}}, batch[0].Columns)
	assert.Equal(t, [][]*string{{text("{0.10,NULL}")}}, batch[0].Rows)
}

func TestTypesAreNamedForARoleWithoutPrivilegesOnTheCatalog(t *testing.T) {
	runner := newRunner(t, 5*time.Second, 100)
	_, err := runner.Run(context.Background(), exactNumbersFixture+`;
		CREATE TYPE exact_numbers.mood AS ENUM ('calm');
		DROP ROLE IF EXISTS exact_numbers_reader;
		CREATE ROLE exact_numbers_reader NOLOGIN NOSUPERUSER;
		GRANT USAGE ON SCHEMA exact_numbers TO exact_numbers_reader;
		GRANT SELECT ON exact_numbers.payments TO exact_numbers_reader`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := runner.Run(context.Background(), "DROP SCHEMA exact_numbers CASCADE; DROP ROLE exact_numbers_reader")
		require.NoError(t, err)
	})

	results, err := runner.Run(context.Background(), `
		SET ROLE exact_numbers_reader;
		SELECT prices, 'calm'::exact_numbers.mood AS mood FROM exact_numbers.payments WHERE id = -9223372036854775808`)

	require.NoError(t, err)
	assert.Equal(t, "_numeric", results[1].Columns[0].Type)
	assert.Regexp(t, `^oid [0-9]+$`, results[1].Columns[1].Type, "an enum keeps its OID, as before")
	assert.Equal(t, [][]*string{{text("{0.10,NULL}"), text("calm")}}, results[1].Rows)
}
