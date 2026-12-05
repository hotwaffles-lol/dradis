package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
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
	checksum   TEXT NOT NULL, -- hex SHA-256 of the file as applied
	applied_at TEXT NOT NULL -- UTC, RFC 3339
)`

type migration struct {
	version  int
	fileName string
	sql      string
	checksum string
}

// Migrate applies, in numeric order, every migration in the root of migrations that hasn't
// been applied yet. Each migration runs in its own transaction: a failure rolls back that
// migration only, leaves earlier ones applied, and stops. Migrations are forward-only.
//
// Migrate refuses to run if a file name is invalid, if the database records a version this
// binary doesn't have (an older binary on a newer database), or if an applied migration's file
// has been edited since it ran. Applied migrations must never change; add a new one instead.
//
// Migrations run inside a transaction, so they can't change PRAGMA foreign_keys; table rebuilds
// that need it off aren't supported yet.
func (s *Store) Migrate(ctx context.Context, migrations fs.FS) error {
	pending, err := readMigrations(migrations)
	if err != nil {
		return err
	}
	if _, err := s.write.ExecContext(ctx, createMigrationsTable); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied, err := s.appliedVersions(ctx)
	if err != nil {
		return err
	}
	byVersion := make(map[int]migration, len(pending))
	for _, m := range pending {
		byVersion[m.version] = m
	}
	for v, sum := range applied {
		m, ok := byVersion[v]
		if !ok {
			return fmt.Errorf("database has migration %d, which this version of DRADIS "+
				"doesn't know; it was probably migrated by a newer version", v)
		}
		if sum != m.checksum {
			return fmt.Errorf("migration %s has been edited since it was applied; "+
				"applied migrations must not change, add a new migration instead", m.fileName)
		}
	}

	for _, m := range pending {
		if _, done := applied[m.version]; done {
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
		result = append(result, migration{
			version:  version,
			fileName: name,
			sql:      string(body),
			checksum: checksum(string(body)),
		})
	}

	slices.SortFunc(result, func(a, b migration) int { return a.version - b.version })
	return result, nil
}

// checksum is the hex SHA-256 of a migration file's contents.
func checksum(sql string) string {
	sum := sha256.Sum256([]byte(sql))
	return hex.EncodeToString(sum[:])
}

// appliedVersions maps each applied version to the checksum recorded when it ran.
func (s *Store) appliedVersions(ctx context.Context) (map[int]string, error) {
	rows, err := s.write.QueryContext(ctx, "SELECT version, checksum FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	defer func() {
		// rows.Err below reports any failure while reading; once every row has been read,
		// Close has nothing left to report.
		_ = rows.Close()
	}()

	applied := map[int]string{}
	for rows.Next() {
		var (
			v   int
			sum string
		)
		if err := rows.Scan(&v, &sum); err != nil {
			return nil, fmt.Errorf("read schema_migrations: %w", err)
		}
		applied[v] = sum
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	return applied, nil
}

func (s *Store) apply(ctx context.Context, m migration) (err error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migration %s: begin: %w", m.fileName, err)
	}
	defer func() {
		if err == nil {
			return
		}
		// ErrTxDone means Commit already ended the transaction (and failed); there's no
		// second fault to report.
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			// errorlint wants %w for every error, but only the migration error is the cause
			// callers should inspect with errors.Is/As. The rollback failure is extra detail
			// for the log, so it's formatted as text (%v) and can't be mistaken for the cause.
			//nolint:errorlint // rollback error is detail, not a cause, see above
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
		"INSERT INTO schema_migrations (version, file_name, checksum, applied_at) "+
			"VALUES (?, ?, ?, ?)",
		m.version, m.fileName, m.checksum, time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("migration %s: record: %w", m.fileName, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("migration %s: commit: %w", m.fileName, err)
	}
	return nil
}
