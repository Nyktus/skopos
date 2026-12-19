// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package sqlite implements the store with SQLite, in one file in the data
// directory. One connection writes, a small pool reads; the write-ahead log
// lets readers work while the writer commits.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/migrate"
)

// FileName is the name of the database file in the data directory.
const FileName = "skopos.db"

// busyTimeout bounds how long a statement waits for a lock. Only the one
// writer takes write locks, so waits are short; the bound keeps a stuck
// lock from hanging a request forever.
const busyTimeout = 5 * time.Second

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Options configure Open.
type Options struct {
	// Dir is the data directory. It is created with mode 0700 if it does
	// not exist.
	Dir    string
	Logger *slog.Logger
	// Now returns the current time; nil means time.Now. Tests replace it.
	Now func() time.Time
	// ReadConns is the number of connections that read; 0 means 4.
	ReadConns int
}

// Store is the SQLite implementation of store.Store.
type Store struct {
	w   *sql.DB // exactly one connection: SQLite has one writer at a time
	r   *sql.DB
	now func() time.Time
}

var _ store.Store = (*Store)(nil)

// Open opens the database in opts.Dir, creates it if needed and brings its
// schema up to date in one transaction. It refuses a database whose schema
// came from a different build.
func Open(ctx context.Context, opts Options) (*Store, error) {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	readConns := opts.ReadConns
	if readConns <= 0 {
		readConns = 4
	}

	path, err := prepareFiles(ctx, opts.Dir, logger)
	if err != nil {
		return nil, err
	}

	w, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)
	w.SetConnMaxIdleTime(0)

	r, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	r.SetMaxOpenConns(readConns)
	r.SetMaxIdleConns(readConns)

	s := &Store{w: w, r: r, now: now}
	if err := s.init(ctx); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("database %s: %w", strconv.Quote(path), err)
	}
	return s, nil
}

// Close closes both connection pools.
func (s *Store) Close() error {
	return errors.Join(s.r.Close(), s.w.Close())
}

// prepareFiles creates the data directory and the database file with
// permissions for the owner only. SQLite gives the write-ahead log and its
// index the permissions of the database file, so creating the file before
// SQLite does covers all three, whatever the umask.
func prepareFiles(ctx context.Context, dir string, logger *slog.Logger) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("data directory %s is not an absolute path", strconv.Quote(dir))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create the data directory: %w", err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("data directory: %w", err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("data directory %s is not a directory", strconv.Quote(dir))
	}
	// An existing directory may be a mount point that Skopos does not
	// own, so it is not changed, only reported.
	if fi.Mode().Perm()&0o077 != 0 {
		logger.LogAttrs(ctx, slog.LevelWarn, "the data directory is accessible to other users; restrict it to mode 0700",
			slog.String("path", dir), slog.String("mode", fi.Mode().Perm().String()))
	}

	path := filepath.Join(dir, FileName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: the path is the configured data directory and a constant file name
	if err != nil {
		return "", fmt.Errorf("create the database file: %w", err)
	}
	fi, err = f.Stat()
	_ = f.Close()
	if err != nil {
		return "", fmt.Errorf("database file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("database file %s is not a regular file", strconv.Quote(path))
	}
	// SQLite keeps the modes of a write-ahead log and index that exist
	// already, for example from a copy.
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(name)
		if err != nil {
			continue
		}
		if fi.Mode().Perm()&0o077 != 0 {
			logger.LogAttrs(ctx, slog.LevelWarn, "a database file is accessible to other users; restrict it to mode 0600",
				slog.String("path", name), slog.String("mode", fi.Mode().Perm().String()))
		}
	}
	return path, nil
}

// dsn builds the connection string. The path goes into a file: URI, escaped,
// so that characters such as "?" or "#" in the data directory cannot add
// parameters. Every setting is a fixed value from this function.
func dsn(path string, writer bool) string {
	q := url.Values{}
	q.Set("_busy_timeout", strconv.FormatInt(busyTimeout.Milliseconds(), 10))
	q.Set("_foreign_keys", "1")
	q.Set("_synchronous", "NORMAL")
	// Defensive mode blocks the SQL features that can corrupt the file on
	// purpose; double-quoted strings as literals are a trap in hand-written
	// SQL.
	q.Set("_defensive", "1")
	q.Set("_dqs", "0")
	// The root file system of the container is read-only; temporary
	// tables and sorts stay in memory.
	q.Add("_pragma", "temp_store(MEMORY)")
	// Functions in the schema run only if they are safe for untrusted
	// schemas, as SQLite recommends.
	q.Add("_pragma", "trusted_schema(0)")
	if writer {
		q.Set("_journal_mode", "WAL")
		// Take the write lock when a transaction begins, so that a
		// transaction never fails on upgrading a read lock.
		q.Set("_txlock", "immediate")
		// Overwrite what is deleted with zeros. Without it, a deleted
		// request stays readable in the file until its pages are used
		// again.
		q.Add("_pragma", "secure_delete(1)")
	} else {
		q.Set("_query_only", "1")
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	return u.String()
}

func (s *Store) init(ctx context.Context) error {
	var mode string
	if err := s.w.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("read journal mode: %w", err)
	}
	if err := checkJournalMode(mode); err != nil {
		return err
	}
	if err := s.migrate(ctx); err != nil {
		return err
	}
	// FTS5 merges a segment on its own once a tenth of it is deleted, in
	// the transaction that deletes; that held the write lock for seconds.
	// Purge merges instead, in short steps. The option is kept in the
	// database, outside the schema.
	if _, err := s.w.ExecContext(ctx, "INSERT INTO request_text (request_text, rank) VALUES ('deletemerge', 0)"); err != nil {
		return fmt.Errorf("configure the search index: %w", err)
	}
	return nil
}

// checkJournalMode refuses any mode but the write-ahead log. SQLite falls
// back to another journal mode where the file system cannot share memory
// between processes, such as some network file systems; readers would then
// block the writer.
func checkJournalMode(mode string) error {
	if mode != "wal" {
		return fmt.Errorf("the write-ahead log is not available on this file system (journal mode %s)", strconv.Quote(mode))
	}
	return nil
}

func (s *Store) migrate(ctx context.Context) error {
	all, err := migrate.Load(migrationFiles, "migrations")
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INTEGER PRIMARY KEY,
			checksum   BLOB    NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT`); err != nil {
			return fmt.Errorf("create the migration table: %w", err)
		}
		applied, err := appliedMigrations(ctx, tx)
		if err != nil {
			return err
		}
		pending, err := migrate.Pending(all, applied)
		if err != nil {
			return err
		}
		at := micros(s.now())
		for _, m := range pending {
			if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
				return fmt.Errorf("migration %04d (%s): %w", m.Version, m.Name, err)
			}
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO schema_migrations (version, checksum, applied_at) VALUES (?, ?, ?)",
				m.Version, m.Checksum, at); err != nil {
				return fmt.Errorf("record migration %04d: %w", m.Version, err)
			}
		}
		return nil
	})
}

func appliedMigrations(ctx context.Context, tx *sql.Tx) ([]migrate.Applied, error) {
	rows, err := tx.QueryContext(ctx, "SELECT version, checksum FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	var applied []migrate.Applied
	for rows.Next() {
		var a migrate.Applied
		if err := rows.Scan(&a.Version, &a.Checksum); err != nil {
			return nil, fmt.Errorf("read applied migrations: %w", err)
		}
		applied = append(applied, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	return applied, nil
}

// tx runs fn in a write transaction and commits if fn succeeds.
func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return mapErr(err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return mapErr(err)
	}
	return mapErr(tx.Commit())
}

// mapErr turns constraint violations into the errors of package store.
func mapErr(err error) error {
	var se *sqlite.Error
	if err == nil || !errors.As(err, &se) {
		return err
	}
	switch se.Code() {
	case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
		return fmt.Errorf("%w: %w", store.ErrConflict, err)
	case sqlite3.SQLITE_CONSTRAINT_CHECK, sqlite3.SQLITE_CONSTRAINT_NOTNULL, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
		return fmt.Errorf("%w: %w", store.ErrInvalid, err)
	}
	return err
}

// micros converts a time to the stored form, microseconds since the epoch.
func micros(t time.Time) int64 {
	return t.UnixMicro()
}

func fromMicros(v int64) time.Time {
	return time.UnixMicro(v).UTC()
}
