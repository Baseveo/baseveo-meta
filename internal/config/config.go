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
	// QueryTimeout bounds a whole request, StatementTimeout each of its statements.
	QueryTimeout time.Duration
	// MaxResultBytes bounds the values of all the results of a request together.
	MaxResultBytes int
	// MaxConcurrentQueries bounds the requests that run at once, each on its own connection.
	MaxConcurrentQueries int
}

// defaultQueryTimeout is the QUERY_TIMEOUT of an installation whose STATEMENT_TIMEOUT is shorter;
// with a longer one, a single statement keeps all the time it was given.
const defaultQueryTimeout = 2 * time.Minute

// Port returns the port the service listens on. It needs no other setting, for the healthcheck
// command.
func Port(lookup func(string) (string, bool)) string {
	return valueOr(lookup, "PORT", "8005")
}

// Load reads the settings through lookup (os.LookupEnv in production) and reports every problem at once.
func Load(lookup func(string) (string, bool)) (Config, error) {
	var problems []error

	settings := Config{
		Port:          Port(lookup),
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

	queryTimeout, err := time.ParseDuration(valueOr(lookup, "QUERY_TIMEOUT", max(defaultQueryTimeout, statementTimeout).String()))
	if err != nil || queryTimeout < time.Millisecond {
		problems = append(problems, errors.New("QUERY_TIMEOUT must be a duration of at least 1ms, such as 2m"))
	}
	settings.QueryTimeout = queryTimeout

	settings.MaxResultBytes, err = strconv.Atoi(valueOr(lookup, "MAX_RESULT_BYTES", "10485760"))
	if err != nil || settings.MaxResultBytes <= 0 {
		problems = append(problems, errors.New("MAX_RESULT_BYTES must be a positive integer"))
	}

	settings.MaxConcurrentQueries, err = strconv.Atoi(valueOr(lookup, "MAX_CONCURRENT_QUERIES", "10"))
	if err != nil || settings.MaxConcurrentQueries <= 0 {
		problems = append(problems, errors.New("MAX_CONCURRENT_QUERIES must be a positive integer"))
	}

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
