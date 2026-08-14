# State database migrations

The internal SQLite database is migrated automatically whenever `vm` opens
state. Migration SQL lives in `internal/state/migrations/`, is embedded in the
binary, and is applied by Goose in ascending numeric order. Goose records each
applied version in `goose_db_version`.

Add one sequentially numbered SQL file for each schema change:

```text
internal/state/migrations/00003_descriptive_name.sql
```

Each file uses Goose `Up` and `Down` annotations. An `Up` migration must be
safe inside one SQLite transaction, preserve accepted existing state, and
populate new canonical tables before readers depend on them. Destructive
column or table removal belongs in a later migration after the replacement has
been exercised and verified. Tests must cover both a fresh database and an
upgrade fixture from the preceding accepted version.

The repository predates Goose migration 1. On first open, a database carrying
the former `schema_migrations` version 1 marker is validated, baselined, and
upgraded. Any other legacy version fails closed. After adoption, only
`goose_db_version` is retained. Databases whose Goose version is newer than the
embedded migrations also fail closed.

Migrations are an internal storage contract. Users should back up `state.db`
before moving durable state to an older `vm` binary and should not run Goose or
edit the migration table directly.
