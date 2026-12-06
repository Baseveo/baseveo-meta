// Package config reads the meta service settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/baseveo/baseveo-go/gatewayauth"
)

// Config holds the meta service settings.
type Config struct {
	Port        string
	DatabaseURL string
	// GatewaySecret is what the gateway sends to show that a request comes from it.
	GatewaySecret string
	// Schema comes first in the search_path of SQL scripts, so unqualified names land in the
	// schema the rest service exposes instead of a schema named after the database user.
	Schema           string
	MaxRows          int
	StatementTimeout time.Duration
}

// Load reads the settings through lookup (os.LookupEnv in production) and reports every problem at once.
func Load(lookup func(string) (string, bool)) (Config, error) {
	var problems []error

	settings := Config{
		Port:          valueOr(lookup, "PORT", "8005"),
		DatabaseURL:   valueOr(lookup, "DATABASE_URL", ""),
		GatewaySecret: valueOr(lookup, "GATEWAY_SECRET", ""),
		Schema:        valueOr(lookup, "DB_SCHEMA", "public"),
	}
	if settings.DatabaseURL == "" {
		problems = append(problems, errors.New("DATABASE_URL is required"))
	}
	if len(settings.GatewaySecret) < gatewayauth.MinimumSecretBytes {
		problems = append(problems, fmt.Errorf("GATEWAY_SECRET must be at least %d bytes", gatewayauth.MinimumSecretBytes))
	}

	maxRows, err := strconv.Atoi(valueOr(lookup, "MAX_ROWS", "1000"))
	if err != nil || maxRows <= 0 {
		problems = append(problems, errors.New("MAX_ROWS must be a positive integer"))
	}
	settings.MaxRows = maxRows

	statementTimeout, err := time.ParseDuration(valueOr(lookup, "STATEMENT_TIMEOUT", "30s"))
	if err != nil || statementTimeout < time.Millisecond {
		problems = append(problems, errors.New("STATEMENT_TIMEOUT must be a duration of at least 1ms, such as 30s"))
	}
	settings.StatementTimeout = statementTimeout

	if len(problems) > 0 {
		return Config{}, errors.Join(problems...)
	}
	return settings, nil
}

func valueOr(lookup func(string) (string, bool), name, fallback string) string {
	if value, found := lookup(name); found && value != "" {
		return value
	}
	return fallback
}
