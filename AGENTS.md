# baseveo-meta

Baseveo Go service: catalog, SQL and saved scripts for Studio, restricted to the `service_role` key. API and configuration in `README.md`.

## Commands

- `make test`: unit tests (`go test -race ./...`), without a database
- `make test-integration`: catalog, scripts and saved scripts on a real Postgres; requires `BASEVEO_META_TEST_DATABASE_URL` pointing to a throwaway database, as a superuser
- `make lint`: golangci-lint v2, `integration` files included
- `make check`: lint, unit tests and build, to run before handing in a change
- End-to-end (`.github/workflows/e2e.yml`): pull requests and manual runs use the shared source stack workflow pinned in this repository.
- CI (`.github/workflows/check.yml`, on every push to `main` and every pull request): lint, `make test build`, then `make test-integration` on a throwaway Postgres 18
- DCO (`.github/workflows/dco.yml`, on every pull request): fails if a commit is not signed off by its own author; rules in `CONTRIBUTING.md` of `Baseveo/.github`
- Security (`.github/workflows/security.yml`, on every push to `main`, every pull request and every Monday): govulncheck, gitleaks on the whole history and zizmor on the workflows, through the workflow shared in `Baseveo/.github` and pinned to one of its commits; false positives of gitleaks go in `.gitleaksignore`
- Release (`.github/workflows/release.yml`, on every `v*.*.*` tag): amd64 and arm64 image pushed to `ghcr.io/baseveo/baseveo-meta`

## Structure

- `internal/catalog`: catalog types (tables, columns, constraints, policies), `Reader` interface, HTTP handler, reading from `pg_catalog` (`postgres.go`)
- `internal/migrations`: applied migrations of the project, read from `baseveo_migrations.schema_migrations`, which `baseveo-go/migrate` writes for the CLI: `Reader` interface, HTTP handler, `postgres.go`. It never creates that schema
- `internal/sqlrunner`: result types, `Runner` interface, HTTP handler, running scripts (simple protocol) and parameterized statements (extended protocol) (`postgres.go`); Postgres condition names come from baseveo-go's `pgcondition`
- `internal/studio`: the scripts and folders that Studio saves: types, `Store` interface, HTTP handler, body checks (`body.go`), `postgres.go`
- `internal/postgres`: migrations of the `baseveo_studio` schema, applied at start; an applied migration never changes, a new one follows it
- `internal/identity`: refuses any role other than `service_role`
- `internal/response`: shared JSON bodies and errors; 404 and 405 as JSON come from baseveo-go's `httperror.WithJSONErrors`
- `internal/health`: `GET /healthz`, with the version the service was built as; `GET /readyz` comes from baseveo-go's `readiness`
- `internal/config`: environment variables

## Security rules not to break

- Every route goes through `identity.RequireServiceRole`, even though the gateway already filters `/meta/v1`.
- A script, a statement or a batch has its own connection, closed after it: never one on a pool connection, which would keep its `SET` and open transactions.
- Parameters go to Postgres apart from the SQL text (`ExecParams`): never build SQL from a value.
- `search_path` set to the exposed schema on each script connection.
- The request roles have no privilege on `baseveo_studio`: no `GRANT` in its migrations.
- Internal errors (connection, catalog) are logged, never returned as is to the client; only a script's Postgres errors are.

## Conventions

- Imports grouped as stdlib, external, then `github.com/baseveo`. Table-driven tests with testify, Arrange-Act-Assert.
- `github.com/baseveo/baseveo-go` is vendored in `vendor/`: after a new tag, `go get github.com/baseveo/baseveo-go@<tag> && go mod tidy && go mod vendor`.
- Every route except `GET /healthz` and `GET /readyz` registers on the `api` mux, wrapped by `gatewayauth` (baseveo-go): nothing else on the root mux, otherwise the route accepts identity headers from anyone.
