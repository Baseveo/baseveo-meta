package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/config"
)

func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, found := values[name]
		return value, found
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	settings, err := config.Load(lookupFrom(map[string]string{"DATABASE_URL": "postgres://db"}))

	require.NoError(t, err)
	assert.Equal(t, config.Config{Port: "8005", DatabaseURL: "postgres://db", Schema: "public", MaxRows: 1000, StatementTimeout: 30 * time.Second}, settings)
}

func TestLoadRefusesUnusableSettings(t *testing.T) {
	tests := []struct {
		name      string
		values    map[string]string
		wantError string
	}{
		{name: "missing database", values: map[string]string{}, wantError: "DATABASE_URL"},
		{name: "zero rows", values: map[string]string{"DATABASE_URL": "x", "MAX_ROWS": "0"}, wantError: "MAX_ROWS"},
		{name: "timeout without unit", values: map[string]string{"DATABASE_URL": "x", "STATEMENT_TIMEOUT": "30"}, wantError: "STATEMENT_TIMEOUT"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := config.Load(lookupFrom(test.values))

			assert.ErrorContains(t, err, test.wantError)
		})
	}
}
