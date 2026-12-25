# baseveo-meta

Catalog and SQL of a Baseveo project, for Studio: list of schemas, of tables and views with their columns, of row level security policies, of applied migrations, running SQL scripts, and saving them in folders.

Part of [Baseveo](https://github.com/Baseveo), an open source backend-as-a-service platform.

## API

The gateway publishes the service under `/meta/v1`, removes this prefix and only lets the `service_role` key through, without a user token. The service checks `X-Baseveo-Role` again: absent, 401 `missing_identity`; anything other than `service_role`, 403 `forbidden`.

| Method | Effect |
| --- | --- |
| `GET /schemas` | the database's schemas, without `pg_*` or `information_schema` |
| `GET /schemas/{schema}/tables` | the schema's tables and views: kind, RLS enabled, estimated rows, primary key, columns (type, nullable, default, identity, generated), foreign keys (name, columns, referenced schema, table and columns, in key order, `on_update` and `on_delete`: `no action`, `restrict`, `cascade`, `set null` or `set default`), `unique_constraints` (name and columns in key order, without the primary key), `check_constraints` (name and `expression`, such as `(price > 0)`), `constraints` (every primary key, foreign key, unique, check and exclusion constraint: name, `type` as `primary_key`, `foreign_key`, `unique`, `check` or `exclusion`, and the complete `definition` to put after `ADD CONSTRAINT name`, options such as `NOT VALID` or `DEFERRABLE` included and names qualified by their schema), all three sorted by name and empty for a view, and `realtime`, `true` when the table is in the `baseveo_realtime` publication; 404 `not_found` if the schema does not exist |
| `GET /schemas/{schema}/policies` | the row level security policies of the schema's tables: table, name, command (`ALL`, `SELECT`, `INSERT`, `UPDATE`, `DELETE`), permissive, roles (`["public"]` for every role), `using` and `with_check` expressions or `null`; 404 `not_found` if the schema does not exist |
| `GET /migrations?limit=&after=` | the migrations of the project that the database has applied: see [Applied migrations](#applied-migrations) |
| `POST /query` | runs a script, a parameterized statement or a batch of them, and returns one result per statement: see [Request bodies](#request-bodies) |
| `/studio/folders`, `/studio/scripts` | the SQL scripts that Studio saves, and their folders: see [Saved scripts](#saved-scripts) |

### Applied migrations

`GET /migrations` lists what `baseveo db push` recorded in `baseveo_migrations.schema_migrations`. It is read-only, and before the first `db push` the list is empty and nothing is created. The services' own migrations and the SQL of the files are never in it.

```bash
curl "$BASEVEO_URL/meta/v1/migrations?limit=2" -H "apikey: $SERVICE_ROLE_KEY"
```

```json
{"migrations": [
  {"version": "20261201090000_create_todos.sql", "applied_at": "2026-12-01T09:05:12.482913Z", "sha256": null},
  {"version": "20261225163000_add_tags.sql", "applied_at": "2026-12-25T16:31:40.120051Z", "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}
], "next_after": "20261225163000_add_tags.sql"}
```

- **Order**: by `version`, the name of the file, in byte order, which is the order `db push` applies them in. A migration added late, with an older name, takes its place by name, not by date.
- **Pages**: `limit` is 100 by default, 1000 at most. Give `next_after` as `after`, URL-encoded, to get the next page; it is `null` on the last one. No migration comes twice.
- **`sha256`** is the digest of the content that was applied, or `null` for a migration applied before digests were recorded: nothing proves its content. The server does not have the files, so it cannot tell whether one changed since, nor which ones are pending: `baseveo db push --dry-run` compares them.

### Request bodies

`POST /query` takes exactly one of `query` or `statements`:

| Body | Runs |
| --- | --- |
| `{"query": "..."}` | a script: one or several statements, without values apart |
| `{"query": "...", "params": [...]}` | one statement with its values, in one transaction; an empty `params` list counts |
| `{"statements": [{"query": "...", "params": [...]}, ...]}` | 1 to 1000 statements, each with optional `params`, in one transaction |

```json
{"query": "UPDATE public.todos SET title = $1 WHERE id = $2", "params": ["milk", "7"]}
```

```json
{"statements": [
  {"query": "INSERT INTO public.todos (title) VALUES ($1)", "params": ["eggs"]},
  {"query": "DELETE FROM public.todos WHERE id = $1", "params": ["3"]}
]}
```

- **Values are never interpolated into the SQL**: they travel apart from it, as Postgres parameters. Put every value that comes from a person in `params`, never in `query`.
- **A parameter is a string or `null`**, in the text form Postgres displays and accepts, which it converts to the type expected there: `"42"` for an `int`, `"{\"a\":1}"` for a `jsonb`. JSON numbers and booleans are refused, since their conversion would be ambiguous (`1.10` or `1.1`). A statement takes at most 65535 parameters.
- **In a batch, the first error rolls back everything**, and `statement` in the error gives the index, from 0, of the statement at fault. Like a script, a batch that holds its own `COMMIT` or `ROLLBACK` gives up this guarantee.

### Response

```json
{"results": [
  {"command": "CREATE TABLE", "columns": [], "rows": [], "truncated": false},
  {"command": "SELECT 2", "columns": [{"name": "title", "type": "text"}], "rows": [["milk"], [null]], "truncated": false}
]}
```

Values are text, as Postgres displays them, or `null`. A result is cut beyond `MAX_ROWS` rows, or at the first row that no longer fits in `MAX_RESULT_BYTES`, which all the results of the request share: `truncated` is then `true`, and `truncated_by` is `rows` or `bytes` (absent otherwise). **A cut result does not undo anything**: the statement runs to its end, `command` counts all its rows, and its writes are kept.

Numbers keep every digit: a `numeric` is `"19.90"` or `"1000.00"`, a `bigint` is `"9223372036854775807"`, and an array is its Postgres text, `"{1.50,NULL}"`. `type` is the name of the column's type in Postgres's catalog (`int4`, `int8`, `numeric`, `float8`, `_numeric` for `numeric[]`), the same for a view, an alias or an expression. A domain is named by its base type, and an array of a domain by the array of that base type: a column of a domain over `numeric(14,2)` is `numeric`, an array of it `_numeric`. A type the service does not know by name, such as an enum, is `oid <number>`. A client reads `numeric` and `int8` values from the text, never through a JavaScript number, which rounds them; `int2`, `int4` and the floats fit in one. This is the rule rest and realtime follow in JSON, where `numeric` and `bigint` values are strings: see [Numbers](https://github.com/Baseveo/baseveo-rest#numbers).

### Errors

Error format: `{"error", "message"}`, plus optional fields that only appear when they have a value: `reason` (precise case), `parameter` (body field or path segment involved, or `body`), `position` and `expected` (accepted values).

| `error` | Status | Fields |
| --- | --- | --- |
| `query_failed` | 400 | Postgres error: `code` (SQLSTATE), `reason` (name of the condition, such as `undefined_column`, or of its class), `detail`, `hint`, `table`, `column`, `constraint`, `position` (character in the script or the statement, starting at 1), `statement` (index in a batch, starting at 0; absent when the error only appears at the final commit, such as a deferred constraint, which `table` and `constraint` then name). `detail` is sent as is: only the `service_role` key reaches meta |
| `statement_timeout` | 503 | same fields, `reason` = `query_canceled` |
| `query_timeout` | 503 | the whole request took longer than `QUERY_TIMEOUT`, and Postgres was told to stop it |
| `too_many_queries` | 503 | `MAX_CONCURRENT_QUERIES` requests were already running, and none ended within 2 seconds: nothing was run. With `Retry-After` |
| `row_too_large` | 400 | a single row is over 64 MB, more than the service holds in memory; the request was stopped |
| `query_cancelled` | 499 | the client closed its request: Postgres stops the script at once and rolls back what it had not committed. This is how Studio's Cancel button works; nobody reads this answer, it marks the access logs |
| `invalid_query` | 400 | `reason`: `invalid_json` (with `position` in the body), `unknown_field` (with `expected` and `suggestion`), `invalid_field_type` (a parameter that is not a string or `null` included), `empty_query`, `query_and_statements` (both or neither given, or `params` next to `statements`), `too_many_statements` (with `expected`), `too_many_params`; `parameter` gives the path in the body, such as `statements.2.params.0`; 413 with `reason` = `body_too_large` for a body over 1 MiB |
| `invalid_input` | 400 | a parameter of `GET /migrations`, named in `parameter`: `invalid_integer`, `out_of_range`, `invalid_version` |
| `database_unavailable` | 503 | |
| `not_found` | 404 | `unknown_schema` (existing schemas in `expected`), `unknown_route` |
| `method_not_allowed` | 405 | accepted methods in `expected` and `Allow` |
| `missing_identity` | 401 | |
| `forbidden` | 403 | `role_not_allowed` |
| `internal_error` | 500 | unreadable catalog or migrations; the details stay in the logs |

### Running scripts and statements

- **As the `DATABASE_URL` user**, owner of the database: RLS does not apply and everything can be changed. The `service_role` key therefore gives full control of the database.
- **One connection per request**, closed afterwards, and at most `MAX_CONCURRENT_QUERIES` at once: `SET`, a transaction left open or a temporary table do not affect the next request.
- **One transaction per script**: an error rolls back the whole script, unless it contains its own `BEGIN` and `COMMIT`.
- **A stopped request keeps what it had committed**: `query_timeout`, `row_too_large`, `statement_timeout` and `query_cancelled` only undo what was not committed yet. A script without a `COMMIT` of its own, and a batch, are undone as a whole, except when they are stopped during their very last commit: check the data before running a write again.

Studio shows the `message` of these errors as is, and "only the first N rows are shown" next to a cut result, whichever limit cut it.
- **`search_path` = `DB_SCHEMA`**: `CREATE TABLE todos` creates `public.todos`, not a table in a schema named after the user.

### Saved scripts

The scripts saved in Studio's SQL editor live in the project's own database: they follow it from one browser to another, and into a full backup of the database.

| Method | Body | Answer |
| --- | --- | --- |
| `GET /studio/folders` | | `{"folders": [...]}`, every folder by name; `parent_id` gives the tree |
| `POST /studio/folders` | `name`, `parent_id` | 201, the folder |
| `PATCH /studio/folders/{id}` | `name`, `parent_id` | 200, the folder |
| `DELETE /studio/folders/{id}` | | 204; only an empty folder can be deleted |
| `GET /studio/scripts` | | `{"scripts": [...]}` by name, without their `content`; `?folder_id=<id>` and `?favorite=true` or `false` filter them |
| `GET /studio/scripts/{id}` | | 200, the script with its `content` |
| `POST /studio/scripts` | `name`, `folder_id`, `content`, `favorite` | 201, the script |
| `PATCH /studio/scripts/{id}` | `name`, `folder_id`, `content`, `favorite` | 200, the script |
| `DELETE /studio/scripts/{id}` | | 204 |

```json
{"id": "0b9f…", "folder_id": null, "name": "Sales by day", "favorite": true, "kind": "sql", "created_by": null, "created_at": "2026-12-25T10:00:00Z", "updated_at": "2026-12-25T10:00:00Z", "content": "SELECT …"}
```

- `POST` only needs a `name`. `PATCH` changes the fields given and leaves the others; `"parent_id": null` or `"folder_id": null` moves to the top.
- A folder's name is unique beside its siblings. Two scripts can have the same name.
- A name holds 1 to 255 characters, a script 1 MiB, a project 10,000 scripts. The body has its own limit on these routes, 2 MiB, since a script grows once escaped in JSON.
- `kind` is always `sql`: `logs` is reserved. `created_by` is `null` in a self-hosted project, which has a single dashboard account.

| `error` | Status | `reason` |
| --- | --- | --- |
| `invalid_input` | 400 | `empty_name`, `name_too_long`, `content_too_large`, `invalid_character` (U+0000, which Postgres cannot store), `folder_cycle` (a folder moved into itself or into one it holds), `empty_update` (nothing to change), `invalid_boolean`, `invalid_field_type`, `unknown_field`, `invalid_json`; 413 with `body_too_large` |
| `not_found` | 404 | `unknown_folder`, `unknown_script`; `parameter` is `id`, or `parent_id` or `folder_id` for the folder to put something in |
| `conflict` | 409 | `name_taken`, `folder_not_empty` |
| `limit_reached` | 422 | |

**The `baseveo_studio` schema is internal.** At start, the service creates it and applies its migrations, under the lock that every Baseveo service shares. `anon`, `authenticated` and `service_role` have no privilege on it, so rest cannot reach it, and its tables can change from one version to the next: go through these routes. `baseveo db dump` leaves it out.

## Configuration

| Variable | Default | Role |
| --- | --- | --- |
| `DATABASE_URL` | required | Database connection, with the user that will run the scripts; it must be allowed to create a schema in the database |
| `GATEWAY_SECRET` | required | The service's own secret, which the gateway sends in `X-Baseveo-Gateway-Secret`; at least 32 bytes. Without it, every route except `/healthz` and `/readyz` answers 401 |
| `DB_SCHEMA` | `public` | Schema where names without a schema land; the one rest exposes |
| `MAX_ROWS` | `1000` | Maximum rows returned per statement |
| `MAX_RESULT_BYTES` | `10485760` (10 MiB) | Maximum size of the values returned by one request, all its results together; each value counts for its text plus 32 bytes. The request body has its own limit, 1 MiB |
| `STATEMENT_TIMEOUT` | `30s` | Maximum duration of a statement; a script can change it for itself |
| `QUERY_TIMEOUT` | `2m`, or `STATEMENT_TIMEOUT` if longer | Maximum duration of a request, all its statements together; a script cannot change it |
| `MAX_CONCURRENT_QUERIES` | `10` | Requests to `POST /query` that run at once, each on its own connection; keep it well under Postgres's `max_connections` |
| `PORT` | `8005` | Listening port |

`GET /healthz` answers without the gateway secret: `{"service":"meta","status":"ok","version"}`, the version being the release tag, or `dev` for a local build. Through the gateway: `GET /meta/v1/healthz` with the `service_role` key.

`GET /readyz` says whether the service can serve requests now, where `/healthz` only says that its process runs. It answers 200, or 503 when the database does not answer: `{"service":"meta","status":"unavailable","version":"v1.2.3","checks":{"database":"unavailable"}}`. The reason is in the service's log (`not ready`, then `ready again`), never in the answer. The service recovers by itself: restarting it would not help. The checks last 2 seconds at most, and nothing listens before the migrations are applied. In the image, `/meta healthcheck` asks for it and exits with 1 when the service is not ready.

## Checking

The `e2e` workflow tests the proposed merge on internal pull requests (except Dependabot) and can also run manually. It builds this checkout with the other stack components and runs the [SDK end-to-end suite](https://github.com/Baseveo/baseveo-js#end-to-end-tests-from-source). The job summary lists the exact revisions.

```bash
make check
```

Integration tests, on a throwaway Postgres and as a superuser (they drop and recreate the `meta_integration`, `meta_service_history`, `baseveo_migrations` and `baseveo_studio` schemas):

```bash
docker run -d --rm --name baseveo-meta-test-db -e POSTGRES_PASSWORD=test -p 127.0.0.1:55475:5432 postgres:18
BASEVEO_META_TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:55475/postgres?sslmode=disable' make test-integration
docker stop baseveo-meta-test-db
```

## Planned work

What is planned, and the known gaps, are described in the [issues of this repository](https://github.com/Baseveo/baseveo-meta/issues). This README describes only what exists.

## License

Apache-2.0, see `LICENSE`. The image holds the licenses of its dependencies in `/licenses`. Contributions are signed off with `git commit -s` (DCO), see [CONTRIBUTING.md](https://github.com/Baseveo/.github/blob/main/CONTRIBUTING.md).
