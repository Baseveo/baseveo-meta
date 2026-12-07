# baseveo-meta

Service Go de Baseveo : catalogue et SQL pour Studio, réservé à la clé `service_role`. API et configuration dans `README.md`.

## Commandes

- `make test` : tests unitaires (`go test -race ./...`), sans base de données
- `make test-integration` : catalogue et scripts sur un vrai Postgres ; demande `BASEVEO_META_TEST_DATABASE_URL` vers une base jetable, en superutilisateur
- `make lint` : golangci-lint v2, fichiers `integration` compris
- `make check` : lint, tests unitaires et compilation, à lancer avant de rendre une modification
- CI (`.github/workflows/check.yml`, à chaque push sur `main` et pull request) : lint, `make test build`, puis `make test-integration` sur un Postgres 18 jetable
- Release (`.github/workflows/release.yml`, à chaque tag `v*.*.*`) : image amd64 et arm64 poussée sur `ghcr.io/baseveo/baseveo-meta`, voir `baseveo-docs/releasing.md`

## Structure

- `internal/catalog` : types du catalogue, interface `Reader`, handler HTTP, lecture dans `pg_catalog` (`postgres.go`)
- `internal/sqlrunner` : types des résultats, interface `Runner`, handler HTTP, exécution des scripts (`postgres.go`), noms des conditions Postgres (`conditions.go`)
- `internal/identity` : refuse tout rôle autre que `service_role`
- `internal/response` : corps JSON et erreurs communs (décision 0016), 404 et 405 en JSON (`WithJSONErrors`)
- `internal/config` : variables d'environnement

## Règles de sécurité à ne pas casser

- Chaque route passe par `identity.RequireServiceRole`, même si le gateway filtre déjà `/meta/v1`.
- Un script a sa propre connexion, fermée après lui : jamais de script sur une connexion du pool, qui garderait ses `SET` et transactions ouvertes.
- `search_path` fixé au schéma exposé à chaque connexion de script.
- Les erreurs internes (connexion, catalogue) sont journalisées, jamais renvoyées telles quelles au client ; seules les erreurs Postgres d'un script le sont.

## Conventions

- Imports groupés stdlib, externes, puis `github.com/baseveo`. Tests table-driven avec testify, Arrange-Act-Assert.
- `github.com/baseveo/baseveo-go` (seulement `gatewayauth`) est vendorisé dans `vendor/` : après un nouveau tag, `go get github.com/baseveo/baseveo-go@<tag> && go mod tidy && go mod vendor`.
- Toutes les routes sauf `GET /healthz` s'enregistrent sur le mux `api`, enveloppé par `gatewayauth` (baseveo-go) : rien d'autre sur le mux racine, sinon la route accepte des en-têtes d'identité de n'importe qui.
