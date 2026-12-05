package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

// Pragmas like foreign_keys and busy_timeout are per-connection, so they must hold on every
// connection in each pool, not just the first one.
func TestOpenAppliesPragmasToEveryConnection(t *testing.T) {
	s, _ := openTemp(t)
	for _, pool := range []struct {
		name      string
		db        *sql.DB
		conns     int
		queryOnly int
	}{
		{"write", s.write, 1, 0},
		{"read", s.read, maxReadConns, 1},
	} {
		t.Run(pool.name, func(t *testing.T) {
			if got := pool.db.Stats().MaxOpenConnections; got != pool.conns {
				t.Errorf("MaxOpenConnections = %d, want %d", got, pool.conns)
			}
			ctx := context.Background()
			for i := range pool.conns {
				conn, err := pool.db.Conn(ctx)
				if err != nil {
					t.Fatalf("conn %d: %v", i, err)
				}
				// Held open so the next iteration is forced onto a different connection.
				defer conn.Close()
				for _, want := range []struct {
					pragma string
					value  string
				}{
					{"journal_mode", "wal"},
					{"foreign_keys", "1"},
					{"busy_timeout", strconv.Itoa(busyTimeoutMS)},
					{"synchronous", "1"}, // NORMAL
					{"query_only", strconv.Itoa(pool.queryOnly)},
				} {
					var got string
					err := conn.QueryRowContext(ctx, "PRAGMA "+want.pragma).Scan(&got)
					if err != nil {
						t.Fatalf("conn %d %s: %v", i, want.pragma, err)
					}
					if got != want.value {
						t.Errorf("conn %d %s = %q, want %q", i, want.pragma, got, want.value)
					}
				}
			}
		})
	}
}

// With immediate transactions, BEGIN itself takes the write lock. Another process's writer
// must then be refused even though the first transaction hasn't written anything yet.
func TestBeginTakesWriteLockImmediately(t *testing.T) {
	s, dir := openTemp(t)
	ctx := context.Background()
	if _, err := s.write.ExecContext(ctx, "CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()

	// The write pool has one connection, held by tx, so stand in for a second process with
	// a pool of its own.
	other, err := sql.Open("sqlite", writeDSN(filepath.Join(dir, dbFileName)))
	if err != nil {
		t.Fatalf("second pool: %v", err)
	}
	defer other.Close()
	conn, err := other.Conn(ctx)
	if err != nil {
		t.Fatalf("second conn: %v", err)
	}
	defer conn.Close()
	// Fail fast instead of waiting out the busy timeout.
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatalf("busy_timeout: %v", err)
	}

	_, err = conn.ExecContext(ctx, "INSERT INTO t (x) VALUES (1)")
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_BUSY {
		t.Fatalf("second writer err = %v, want SQLITE_BUSY", err)
	}
}

func TestReadPoolCannotWrite(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.write.ExecContext(t.Context(), "CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	_, err := s.read.ExecContext(t.Context(), "INSERT INTO t (x) VALUES (1)")
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_READONLY {
		t.Fatalf("insert through read pool err = %v, want SQLITE_READONLY", err)
	}
}

// Under WAL, an open read transaction doesn't stop a write from committing, and keeps seeing
// the data as it was when the read began.
func TestReadTransactionDoesNotBlockWrite(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.write.ExecContext(t.Context(), "CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	readTx, err := s.read.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("begin read: %v", err)
	}
	defer readTx.Rollback()
	countRows := func() int {
		t.Helper()
		var n int
		if err := readTx.QueryRowContext(t.Context(),
			"SELECT count(*) FROM t").Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	if n := countRows(); n != 0 {
		t.Fatalf("count before write = %d, want 0", n)
	}

	// Well under busy_timeout: a write waiting for the reader would hit this deadline.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.write.ExecContext(ctx, "INSERT INTO t (x) VALUES (1)"); err != nil {
		t.Fatalf("write during read transaction: %v", err)
	}
	if n := countRows(); n != 0 {
		t.Errorf("read transaction saw a later write: count = %d, want 0", n)
	}
}

func TestPingFailsIfEitherPoolIsClosed(t *testing.T) {
	for _, closePool := range []string{"write", "read"} {
		t.Run(closePool, func(t *testing.T) {
			s, _ := openTemp(t)
			pool := s.write
			if closePool == "read" {
				pool = s.read
			}
			if err := pool.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			if err := s.Ping(context.Background()); err == nil {
				t.Errorf("Ping succeeded with the %s pool closed", closePool)
			}
		})
	}
}

func TestOpenRejectsCorruptDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, dirPerm); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	garbage := []byte("this is not an SQLite database, just some text that is long enough")
	if err := os.WriteFile(filepath.Join(dir, dbFileName), garbage, filePerm); err != nil {
		t.Fatalf("write: %v", err)
	}
	if s, err := Open(t.Context(), dir); err == nil {
		s.Close()
		t.Fatal("Open succeeded on a corrupt file, want error")
	}
}

func TestOpenCreatesPrivateFiles(t *testing.T) {
	s, dir := openTemp(t)

	// Force a write so SQLite creates the WAL file too.
	if _, err := s.write.ExecContext(t.Context(), "CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	assertPerm(t, dir, dirPerm)
	assertPerm(t, filepath.Join(dir, dbFileName), filePerm)
	assertPerm(t, filepath.Join(dir, dbFileName+"-wal"), filePerm)
}

func TestOpenReopensExistingDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := first.write.ExecContext(t.Context(), "CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer second.Close()
	if _, err := second.write.ExecContext(t.Context(), "INSERT INTO t (x) VALUES (1)"); err != nil {
		t.Fatalf("table missing after reopen: %v", err)
	}
}

func TestOpenRejectsDataDirThatIsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Open(t.Context(), path); err == nil {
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

// The path goes into a file: URI, so characters with meaning in URIs must be escaped.
func TestOpenPathWithSpecialCharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my data %20 ?x=1 #frag")
	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if _, err := s.write.ExecContext(t.Context(), "CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	// Open creates the file itself, so its existence proves nothing: ask SQLite which file
	// each pool actually opened. (On macOS the temp dir is behind a symlink.)
	want, err := filepath.EvalSymlinks(filepath.Join(dir, dbFileName))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	for name, pool := range map[string]*sql.DB{"write": s.write, "read": s.read} {
		var seq int
		var schema, file string
		err := pool.QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&seq, &schema, &file)
		if err != nil {
			t.Fatalf("%s pool database_list: %v", name, err)
		}
		got, err := filepath.EvalSymlinks(file)
		if err != nil || got != want {
			t.Errorf("%s pool opened %q (%v), want %q", name, file, err, want)
		}
	}
}
