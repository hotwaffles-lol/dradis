// Package store owns DRADIS's SQLite database: opening it with the right settings, and
// (from chunk 3) all queries against it.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
)

const (
	dbFileName = "dradis.db"

	// Data stays readable only by the account running DRADIS.
	dirPerm  os.FileMode = 0o700
	filePerm os.FileMode = 0o600

	// How long a connection waits for another writer before giving up. 5 s is common SQLite
	// guidance for low-contention apps; DRADIS has a handful of users at most.
	busyTimeoutMS = 5000

	// Connections in the read pool. Each holds its own page cache (about 2 MiB by default), and
	// a handful of users rarely load more than a few pages at once; raise it if requests are
	// seen waiting for a connection.
	maxReadConns = 4
)

// Store is the application's handle on the database. Safe for concurrent use.
//
// It holds two pools on the same file. SQLite allows one writer at a time, so the write pool
// has a single connection: writes queue in Go instead of each spinning on busy_timeout. The
// read pool has several connections that can never write (query_only), and under WAL they
// read alongside the writer without waiting for it.
type Store struct {
	write *sql.DB
	read  *sql.DB
}

// Open creates dataDir (mode 0700) and the database file (mode 0600) if they don't exist, then
// opens the database. An existing dataDir keeps its current permissions. ctx bounds the
// initial connection check.
func Open(ctx context.Context, dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, dirPerm); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	info, err := os.Stat(dataDir)
	if err != nil {
		return nil, fmt.Errorf("stat data dir: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("data dir is not a directory")
	}

	path := filepath.Join(dataDir, dbFileName)
	// Create the file ourselves so it gets 0600; SQLite would create it with the process
	// umask (usually 0644). SQLite gives the -wal and -shm files the same mode as this file.
	// gosec flags opening a file from a variable path (G304, file inclusion). The path is
	// DRADIS_DATA_DIR, set by the operator, plus a constant file name; no request data can
	// reach it, so the warning doesn't apply.
	//nolint:gosec // operator-configured path, not request data, see above
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, filePerm)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}

	// The writer opens first: it switches the file to WAL mode (which then persists in the
	// file), and the read-only connections can't.
	write, err := openPool(ctx, writeDSN(path), 1)
	if err != nil {
		return nil, fmt.Errorf("open database for writing: %w", err)
	}
	read, err := openPool(ctx, readDSN(path), maxReadConns)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open database for reading: %w", err), write.Close())
	}
	return &Store{write: write, read: read}, nil
}

// openPool opens a pool of at most maxConns connections, all kept open when idle.
func openPool(ctx context.Context, dsn string, maxConns int) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	// sql.Open is lazy; ping so a bad path or DSN fails here rather than on first query.
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

// Settings go in the DSN, not in one-off PRAGMA statements, because database/sql pools
// connections and a PRAGMA only affects the connection that ran it.

// writeDSN builds the write pool's connection string.
func writeDSN(path string) string {
	query := commonPragmas()
	// Ahead of the others so the file is in WAL mode before anything else runs.
	query["_pragma"] = append([]string{"journal_mode(WAL)"}, query["_pragma"]...)
	// BEGIN takes the write lock up front. With the default (deferred), a read transaction
	// that later writes can fail with SQLITE_BUSY immediately, ignoring busy_timeout. This
	// still matters with one connection per process: a second process (a backup, say) can
	// hold the lock.
	query.Set("_txlock", "immediate")
	return fileURI(path, query)
}

// readDSN builds the read pool's connection string. Transactions stay deferred, so reads
// never take the write lock.
func readDSN(path string) string {
	query := commonPragmas()
	// A write through the read pool is a bug; this makes it fail loudly.
	query.Add("_pragma", "query_only(1)")
	return fileURI(path, query)
}

func commonPragmas() url.Values {
	query := url.Values{}
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "busy_timeout("+strconv.Itoa(busyTimeoutMS)+")")
	// In WAL mode, NORMAL never corrupts the database. A power cut or OS crash can lose the
	// last few commits; an application crash loses nothing. SQLite recommends it for WAL
	// (https://www.sqlite.org/pragma.html#pragma_synchronous); FULL syncs on every commit.
	query.Add("_pragma", "synchronous(NORMAL)")
	return query
}

func fileURI(path string, query url.Values) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + query.Encode()
}

// Close closes the database. Call it after the HTTP server has stopped.
func (s *Store) Close() error {
	return errors.Join(s.read.Close(), s.write.Close())
}

// Ping checks both pools can reach the database, for health checks.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.write.PingContext(ctx); err != nil {
		return fmt.Errorf("write pool: %w", err)
	}
	if err := s.read.PingContext(ctx); err != nil {
		return fmt.Errorf("read pool: %w", err)
	}
	return nil
}
