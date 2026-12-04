package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

// Pragmas like foreign_keys and busy_timeout are per-connection, so they must hold on every
// connection in the pool, not just the first one.
func TestOpenAppliesPragmasToEveryConnection(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()

	const connCount = 3
	s.db.SetMaxOpenConns(connCount)
	for i := range connCount {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatalf("conn %d: %v", i, err)
		}
		// Held open so the next iteration is forced onto a different connection.
		defer conn.Close()

		var journalMode string
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
			t.Fatalf("conn %d journal_mode: %v", i, err)
		}
		if journalMode != "wal" {
			t.Errorf("conn %d journal_mode = %q, want wal", i, journalMode)
		}

		var foreignKeys int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", i, err)
		}
		if foreignKeys != 1 {
			t.Errorf("conn %d foreign_keys = %d, want 1", i, foreignKeys)
		}

		var busyTimeout int
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
			t.Fatalf("conn %d busy_timeout: %v", i, err)
		}
		if busyTimeout != busyTimeoutMS {
			t.Errorf("conn %d busy_timeout = %d, want %d", i, busyTimeout, busyTimeoutMS)
		}
	}
}

// With immediate transactions, BEGIN itself takes the write lock. A second writer must then be
// refused even though the first transaction hasn't written anything yet.
func TestBeginTakesWriteLockImmediately(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()

	if _, err := s.db.ExecContext(ctx, "CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()

	other, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatalf("second conn: %v", err)
	}
	defer other.Close()
	// Fail fast instead of waiting out the busy timeout.
	if _, err := other.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatalf("busy_timeout: %v", err)
	}

	_, err = other.ExecContext(ctx, "INSERT INTO t (x) VALUES (1)")
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY {
		t.Fatalf("second writer err = %v, want SQLITE_BUSY", err)
	}
}

func TestOpenCreatesPrivateFiles(t *testing.T) {
	s, dir := openTemp(t)

	// Force a write so SQLite creates the WAL file too.
	if _, err := s.db.Exec("CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	assertPerm(t, dir, dirPerm)
	assertPerm(t, filepath.Join(dir, dbFileName), filePerm)
	assertPerm(t, filepath.Join(dir, dbFileName+"-wal"), filePerm)
}

func TestOpenReopensExistingDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first, err := Open(dir)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := first.db.Exec("CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := Open(dir)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer second.Close()
	if _, err := second.db.Exec("INSERT INTO t (x) VALUES (1)"); err != nil {
		t.Fatalf("table missing after reopen: %v", err)
	}
}

func TestOpenRejectsDataDirThatIsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open succeeded on a file path, want error")
	}
}

func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", filepath.Base(path), got, want)
	}
}
