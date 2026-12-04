package store

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// migrationName is "<version>_<lowercase_name>.sql", e.g. "3_create_bookmarks.sql".
// Leading zeros are allowed ("0003_…"); the number, not the text, decides the order.
var migrationName = regexp.MustCompile(`^([0-9]+)_[a-z0-9_]+\.sql$`)

const createMigrationsTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER PRIMARY KEY,
	file_name  TEXT NOT NULL,
	applied_at TEXT NOT NULL -- UTC, RFC 3339
)`

type migration struct {
	version  int
	fileName string
	sql      string
}

// Migrate applies, in numeric order, every migration in the root of migrations that hasn't
// been applied yet. Each migration runs in its own transaction: a failure rolls back that
// migration only, leaves earlier ones applied, and stops. Migrations are forward-only.
//
// Migrate refuses to run if a file name is invalid or if the database records a version this
// binary doesn't have (an older binary on a newer database).
//
// Migrations run inside a transaction, so they can't change PRAGMA foreign_keys; table rebuilds
// that need it off aren't supported yet.
func (s *Store) Migrate(ctx context.Context, migrations fs.FS) error {
	pending, err := readMigrations(migrations)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, createMigrationsTable); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied, err := s.appliedVersions(ctx)
	if err != nil {
		return err
	}
	known := make(map[int]bool, len(pending))
	for _, m := range pending {
		known[m.version] = true
	}
	for v := range applied {
		if !known[v] {
			return fmt.Errorf("database has migration %d, which this version of DRADIS "+
				"doesn't know; it was probably migrated by a newer version", v)
		}
	}

	for _, m := range pending {
		if applied[m.version] {
			continue
		}
		if err := s.apply(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// readMigrations loads and validates every file before anything runs, so a bad file name
// can't leave the database half-migrated.
func readMigrations(migrations fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(migrations, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}

	var result []migration
	seen := map[int]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			return nil, fmt.Errorf("migration %q: subdirectories aren't allowed", name)
		}
		match := migrationName.FindStringSubmatch(name)
		if match == nil {
			return nil, fmt.Errorf("migration %q: name must look like 1_create_users.sql", name)
		}
		version, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, fmt.Errorf("migration %q: %w", name, err)
		}
		if version < 1 {
			return nil, fmt.Errorf("migration %q: version must be 1 or higher", name)
		}
		if other, ok := seen[version]; ok {
			return nil, fmt.Errorf("migrations %q and %q have the same version", other, name)
		}
		seen[version] = name

		body, err := fs.ReadFile(migrations, name)
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", name, err)
		}
		result = append(result, migration{version: version, fileName: name, sql: string(body)})
	}

	slices.SortFunc(result, func(a, b migration) int { return a.version - b.version })
	return result, nil
}

func (s *Store) appliedVersions(ctx context.Context) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	defer rows.Close()

	applied := map[int]bool{}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("read schema_migrations: %w", err)
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	return applied, nil
}

func (s *Store) apply(ctx context.Context, m migration) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migration %s: begin: %w", m.fileName, err)
	}
	defer func() {
		if err == nil {
			return
		}
		if rbErr := tx.Rollback(); rbErr != nil {
			err = fmt.Errorf("%w (rollback also failed: %v)", err, rbErr)
		}
	}()

	// Re-check under the write lock: another process may have applied this migration after
	// Migrate read the list.
	var exists int
	err = tx.QueryRowContext(ctx,
		"SELECT count(*) FROM schema_migrations WHERE version = ?", m.version,
	).Scan(&exists)
	if err != nil {
		return fmt.Errorf("migration %s: check: %w", m.fileName, err)
	}
	if exists > 0 {
		return tx.Commit()
	}

	if _, err = tx.ExecContext(ctx, m.sql); err != nil {
		return fmt.Errorf("migration %s: %w", m.fileName, err)
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO schema_migrations (version, file_name, applied_at) VALUES (?, ?, ?)",
		m.version, m.fileName, time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("migration %s: record: %w", m.fileName, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("migration %s: commit: %w", m.fileName, err)
	}
	return nil
}
