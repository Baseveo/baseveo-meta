package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/config"
)

const gatewaySecret = "a-gateway-secret-of-at-least-32-bytes"

func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, found := values[name]
		return value, found
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	settings, err := config.Load(lookupFrom(map[string]string{"DATABASE_URL": "postgres://db", "GATEWAY_SECRET": gatewaySecret}))

	require.NoError(t, err)
	assert.Equal(t, config.Config{Port: "8005", DatabaseURL: "postgres://db", GatewaySecret: gatewaySecret, Schema: "public", MaxRows: 1000, StatementTimeout: 30 * time.Second}, settings)
}

func TestLoadRefusesUnusableSettings(t *testing.T) {
	tests := []struct {
		name      string
		values    map[string]string
		wantError string
	}{
		{name: "missing database", values: map[string]string{}, wantError: "DATABASE_URL"},
		{name: "missing gateway secret", values: map[string]string{"DATABASE_URL": "x"}, wantError: "GATEWAY_SECRET must be at least 32 bytes"},
		{name: "short gateway secret", values: map[string]string{"DATABASE_URL": "x", "GATEWAY_SECRET": "short"}, wantError: "GATEWAY_SECRET must be at least 32 bytes"},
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
