.PHONY: build test test-integration lint check

build:
	go build -o bin/meta ./cmd/meta

test:
	go test -race ./...

# Needs BASEVEO_META_TEST_DATABASE_URL pointing at a disposable database, as a superuser:
# the tests drop and create the meta_integration, meta_service_history, baseveo_migrations and
# baseveo_studio schemas.
test-integration:
	go test -race -count=1 -tags integration ./internal/catalog/... ./internal/migrations/... ./internal/sqlrunner/... ./internal/studio/...

lint:
	golangci-lint run ./...

check: lint test build
