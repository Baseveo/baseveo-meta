# baseveo-meta

Catalogue et SQL d'un projet Baseveo, pour Studio : liste des schémas, des tables et vues avec leurs colonnes, et exécution de scripts SQL.

Fait partie de Baseveo, une plateforme backend-as-a-service open source. Vue d'ensemble des services : `baseveo-docs/architecture.md`. Choix de conception : `baseveo-docs/decisions/0010-meta-et-studio.md`.

## API

Le gateway publie le service sous `/meta/v1`, retire ce préfixe et n'y laisse passer que la clé `service_role`, sans jeton utilisateur. Le service revérifie `X-Baseveo-Role` : absent, 401 `missing_identity` ; autre que `service_role`, 403 `forbidden`.

| Méthode | Effet |
| --- | --- |
| `GET /schemas` | schémas de la base, sans `pg_*` ni `information_schema` |
| `GET /schemas/{schema}/tables` | tables et vues du schéma : type, RLS activée, lignes estimées, clé primaire, colonnes (type, nullable, défaut, identité, générée) ; 404 `not_found` si le schéma n'existe pas |
| `POST /query` | exécute `{"query": "..."}` et renvoie un résultat par instruction |

Réponse de `POST /query` :

```json
{"results": [
  {"command": "CREATE TABLE", "columns": [], "rows": [], "truncated": false},
  {"command": "SELECT 2", "columns": [{"name": "title", "type": "text"}], "rows": [["milk"], [null]], "truncated": false}
]}
```

Les valeurs sont du texte, comme Postgres les affiche, ou `null`. Au-delà de `MAX_ROWS` lignes, la suite est lue mais pas renvoyée, et `truncated` vaut `true`.

### Erreurs

Format de la décision 0016 : `{"error", "message"}`, plus des champs facultatifs qui n'apparaissent que s'ils ont une valeur : `reason` (cas précis), `parameter` (champ du corps ou segment du chemin en cause, ou `body`), `position` et `expected` (valeurs acceptées).

| `error` | Statut | Champs |
| --- | --- | --- |
| `query_failed` | 400 | erreur de Postgres : `code` (SQLSTATE), `reason` (nom de la condition, comme `undefined_column`, ou de sa classe), `detail`, `hint`, `table`, `column`, `constraint`, `position` (caractère du script, à partir de 1). `detail` est envoyé tel quel : seule la clé `service_role` atteint meta |
| `statement_timeout` | 503 | mêmes champs, `reason` = `query_canceled` |
| `invalid_query` | 400 | `reason` : `invalid_json` (avec `position` dans le corps), `unknown_field` (avec `expected` et `suggestion`), `invalid_field_type`, `empty_query` ; 413 avec `reason` = `body_too_large` pour un corps au-delà de 1 Mio |
| `database_unavailable` | 503 | |
| `not_found` | 404 | `unknown_schema` (schémas existants dans `expected`), `unknown_route` |
| `method_not_allowed` | 405 | méthodes acceptées dans `expected` et `Allow` |
| `missing_identity` | 401 | |
| `forbidden` | 403 | `role_not_allowed` |
| `internal_error` | 500 | catalogue illisible ; le détail reste dans les logs |

### Exécution des scripts

- **Avec l'utilisateur de `DATABASE_URL`**, propriétaire de la base : la RLS ne s'applique pas et tout est modifiable. La clé `service_role` donne donc le contrôle complet de la base.
- **Une connexion par script**, fermée ensuite : `SET`, transaction laissée ouverte ou table temporaire ne touchent pas le script suivant.
- **Une transaction par script** : une erreur annule tout le script, sauf s'il contient ses propres `BEGIN` et `COMMIT`.
- **`search_path` = `DB_SCHEMA`** : `CREATE TABLE todos` crée `public.todos`, et pas une table dans un schéma homonyme de l'utilisateur.

## Configuration

| Variable | Défaut | Rôle |
| --- | --- | --- |
| `DATABASE_URL` | obligatoire | Connexion à la base, avec l'utilisateur qui exécutera les scripts |
| `GATEWAY_SECRET` | obligatoire | Secret propre au service, que le gateway envoie dans `X-Baseveo-Gateway-Secret` ; 32 octets au moins. Sans lui, toute route sauf `/healthz` répond 401 |
| `DB_SCHEMA` | `public` | Schéma où arrivent les noms sans schéma ; celui que rest expose |
| `MAX_ROWS` | `1000` | Lignes renvoyées au plus par instruction |
| `STATEMENT_TIMEOUT` | `30s` | Durée maximum d'une instruction |
| `PORT` | `8005` | Port d'écoute |

## Vérifier

```bash
make check
```

Tests d'intégration, sur un Postgres jetable et en superutilisateur (ils suppriment et recréent le schéma `meta_integration`) :

```bash
docker run -d --rm --name baseveo-meta-test-db -e POSTGRES_PASSWORD=test -p 127.0.0.1:55475:5432 postgres:18
BASEVEO_META_TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:55475/postgres?sslmode=disable' make test-integration
docker stop baseveo-meta-test-db
```

## Pas encore fait

- Annulation d'une requête longue depuis Studio, historique des scripts.
- Fonctions, types, index, politiques et rôles dans le catalogue.

## Licence

Apache-2.0, voir `LICENSE`. Contributions signées avec `git commit -s` (DCO), voir `baseveo-docs/CONTRIBUTING.md`.
