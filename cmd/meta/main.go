// Command meta runs the Baseveo meta service: the catalog and SQL API behind Studio.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/baseveo/baseveo-go/gatewayauth"
	"github.com/baseveo/baseveo-go/httperror"
	"github.com/baseveo/baseveo-go/readiness"
	"github.com/baseveo/baseveo-go/requestid"
	"github.com/baseveo/baseveo-meta/internal/catalog"
	"github.com/baseveo/baseveo-meta/internal/config"
	"github.com/baseveo/baseveo-meta/internal/health"
	"github.com/baseveo/baseveo-meta/internal/identity"
	"github.com/baseveo/baseveo-meta/internal/migrations"
	"github.com/baseveo/baseveo-meta/internal/postgres"
	"github.com/baseveo/baseveo-meta/internal/sqlrunner"
	"github.com/baseveo/baseveo-meta/internal/studio"
)

// version is set at build time (-ldflags "-X main.version=v1.2.3") by the release image, and
// reported by /healthz and /readyz.
var version = "dev"

const (
	readHeaderTimeout = 5 * time.Second
	shutdownTimeout   = 10 * time.Second
)

func main() {
	// Every log line written with a request's context carries the gateway's request ID. The
	// default handler cannot be wrapped: it writes through the log package, which SetDefault
	// sends back to slog.
	slog.SetDefault(slog.New(requestid.LogHandler(slog.NewTextHandler(os.Stderr, nil))))
	// "meta healthcheck" tells whether the service running in the same container is ready: the
	// image holds no other program to ask it.
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		if err := readiness.Probe(context.Background(), config.Port(os.LookupEnv)); err != nil {
			slog.Error("healthcheck", "error", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("service stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	settings, err := config.Load(os.LookupEnv)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	signalContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(signalContext, settings.DatabaseURL)
	if err != nil {
		return fmt.Errorf("create database pool: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(signalContext); err != nil {
		return fmt.Errorf("reach database: %w", err)
	}

	if err := postgres.Migrate(signalContext, pool); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	runner, err := sqlrunner.NewPostgres(settings.DatabaseURL, settings.Schema, sqlrunner.Limits{
		StatementTimeout: settings.StatementTimeout,
		QueryTimeout:     settings.QueryTimeout,
		MaxRows:          settings.MaxRows,
		MaxResultBytes:   settings.MaxResultBytes,
		MaxConcurrent:    settings.MaxConcurrentQueries,
	})
	if err != nil {
		return fmt.Errorf("prepare SQL runner: %w", err)
	}

	guard, err := gatewayauth.New(settings.GatewaySecret)
	if err != nil {
		return fmt.Errorf("create gateway guard: %w", err)
	}

	// Health checks stay outside the guard: they carry no identity and reveal nothing but the
	// version.
	router := http.NewServeMux()
	router.Handle("GET /healthz", health.NewHandler("meta", version))
	router.Handle("GET "+readiness.Path, readiness.NewHandler("meta", version, slog.Default(), readiness.Check{Name: "database", Run: pool.Ping}))
	api := http.NewServeMux()
	catalog.NewHandler(catalog.NewPostgres(pool)).Register(api, identity.RequireServiceRole)
	migrations.NewHandler(migrations.NewPostgres(pool)).Register(api, identity.RequireServiceRole)
	sqlrunner.NewHandler(runner).Register(api, identity.RequireServiceRole)
	studio.NewHandler(studio.NewPostgres(pool)).Register(api, identity.RequireServiceRole)
	router.Handle("/", guard.Wrap(httperror.WithJSONErrors(api)))

	address := ":" + settings.Port
	server := &http.Server{
		Addr:              address,
		Handler:           requestid.Middleware(router),
		ReadHeaderTimeout: readHeaderTimeout,
	}

	serverErrors := make(chan error, 1)
	go func() {
		slog.Info("listening", "address", address)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-signalContext.Done():
	}

	// A fresh context: the signal context is already cancelled at this point.
	shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return server.Shutdown(shutdownContext)
}
