# internal/store

How the package works is in its doc comments (`go doc ./internal/store`). These are the rules
for changing it.

## Migrations

- **Never edit a migration that has been applied anywhere.** `Migrate` records a SHA-256 of
  each file and refuses to start if an applied file changes. To change the schema, add a new
  file with the next number.
- File names: `<version>_<lowercase_name>.sql`, e.g. `3_create_bookmarks.sql`. Order is by the
  number, not the text.
- Each migration runs in one transaction, so it can't change `PRAGMA foreign_keys`. A table
  rebuild that needs foreign keys off isn't supported yet; raise it before writing one.
- `.sql` files are pinned to LF line endings (`.gitattributes`) so checksums match on every
  platform.

## Connection settings

Set SQLite options in `commonPragmas()`, `writeDSN()` or `readDSN()` in `store.go`, never with
a one-off `PRAGMA` statement: `database/sql` pools connections, and a `PRAGMA` only configures
the connection that ran it. Add a per-connection assertion for any new setting to
`TestOpenAppliesPragmasToEveryConnection`.

## Read and write pools

- Anything that writes, and any read that must see the result of a write in progress, uses
  `s.write`. Everything else reads through `s.read`.
- The write pool has **one connection**. While a transaction is open on it, any other
  `s.write` call in the same goroutine waits for that connection forever. Inside a
  transaction, run every statement on the `*sql.Tx`, never on `s.write`.
- The read pool sees every write committed before its query (or transaction) began, not
  writes still inside an open transaction. Under WAL, a read transaction keeps seeing the data
  as it was when it started.
- Writes through `s.read` fail with `SQLITE_READONLY` (`query_only`). That's deliberate; use
  `s.write`.

## Queries (from chunk 3)

- Every function that reads or writes user data takes the owner's user ID as a parameter and
  filters by it (hard rule 5 in `docs/design.md`). Add a test that another user's ID gets
  nothing back.
- Store instants as UTC text in RFC 3339 format.
- Record IDs come from `internal/id`.
