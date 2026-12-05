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
)

// Store is the application's handle on the database. Safe for concurrent use.
type Store struct {
	db *sql.DB
}

// Open creates dataDir (mode 0700) and the database file (mode 0600) if they don't exist, then
// opens the database. An existing dataDir keeps its current permissions.
func Open(dataDir string) (*Store, error) {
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
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, filePerm)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}

	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// sql.Open is lazy; ping so a bad path or DSN fails here rather than on first query.
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	return &Store{db: db}, nil
}

// dsn builds the connection string. Settings go here, not in one-off PRAGMA statements,
// because database/sql pools connections and a PRAGMA only affects the connection that ran it.
func dsn(path string) string {
	query := url.Values{}
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "busy_timeout("+strconv.Itoa(busyTimeoutMS)+")")
	// BEGIN takes the write lock up front. With the default (deferred), a read transaction
	// that later writes can fail with SQLITE_BUSY immediately, ignoring busy_timeout.
	query.Set("_txlock", "immediate")
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + query.Encode()
}

// Close closes the database. Call it after the HTTP server has stopped.
func (s *Store) Close() error {
	return s.db.Close()
}

// Ping checks the database is reachable, for health checks.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}
