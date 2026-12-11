// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package migrate loads the schema migrations of a store and decides which
// of them a database still needs. Migrations only go forward. Each applied
// migration is remembered with a checksum, so that a database whose schema
// came from a different text of the same migration is refused instead of
// drifting silently.
package migrate

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// Migration is one numbered step of the schema.
type Migration struct {
	Version  int
	Name     string
	SQL      string
	Checksum []byte
}

// Applied is a migration as a database recorded it.
type Applied struct {
	Version  int
	Checksum []byte
}

// Errors that Pending returns, wrapped with details.
var (
	ErrChanged = errors.New("an applied migration differs from the one in this build")
	ErrNewer   = errors.New("the database has a newer schema than this build")
	ErrGap     = errors.New("the applied migrations have a gap")
)

// Load reads the migrations in dir of fsys. File names are a version of four
// digits, an underscore, a name and ".sql", such as "0001_initial.sql".
// Versions start at 1 and have no gaps.
func Load(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var ms []Migration
	for _, e := range entries {
		if e.IsDir() {
			return nil, fmt.Errorf("migration directory contains a directory: %s", e.Name())
		}
		version, name, err := parseName(e.Name())
		if err != nil {
			return nil, err
		}
		if version != len(ms)+1 {
			return nil, fmt.Errorf("migration %s: expected version %04d", e.Name(), len(ms)+1)
		}
		b, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", e.Name(), err)
		}
		ms = append(ms, Migration{Version: version, Name: name, SQL: string(b), Checksum: Checksum(b)})
	}
	if len(ms) == 0 {
		return nil, errors.New("no migrations found")
	}
	return ms, nil
}

func parseName(file string) (int, string, error) {
	base, ok := strings.CutSuffix(file, ".sql")
	if !ok {
		return 0, "", fmt.Errorf("migration %s: not an .sql file", file)
	}
	num, name, ok := strings.Cut(base, "_")
	if !ok || len(num) != 4 || name == "" {
		return 0, "", fmt.Errorf("migration %s: name must look like 0001_name.sql", file)
	}
	v, err := strconv.Atoi(num)
	if err != nil || v < 1 {
		return 0, "", fmt.Errorf("migration %s: version must be a number from 0001", file)
	}
	return v, name, nil
}

// Checksum returns the SHA-256 of a migration. Line endings are normalized
// first, so that a checkout with CRLF line endings yields the same sum.
func Checksum(b []byte) []byte {
	sum := sha256.Sum256(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
	return sum[:]
}

// Pending returns the migrations of all that applied lacks, in order. It
// fails if an applied migration has a different checksum, if the database
// knows a version that all does not, or if applied has a gap.
func Pending(all []Migration, applied []Applied) ([]Migration, error) {
	byVersion := make(map[int]Applied, len(applied))
	maxApplied := 0
	for _, a := range applied {
		byVersion[a.Version] = a
		maxApplied = max(maxApplied, a.Version)
	}
	if maxApplied > len(all) {
		return nil, fmt.Errorf("%w: the database is at version %d, this build knows up to %d; use a newer build",
			ErrNewer, maxApplied, len(all))
	}
	if len(byVersion) != maxApplied || len(applied) != maxApplied {
		return nil, fmt.Errorf("%w: %d migrations recorded up to version %d", ErrGap, len(applied), maxApplied)
	}
	for _, m := range all[:maxApplied] {
		a, ok := byVersion[m.Version]
		if !ok {
			return nil, fmt.Errorf("%w: version %04d is missing", ErrGap, m.Version)
		}
		if !bytes.Equal(a.Checksum, m.Checksum) {
			return nil, fmt.Errorf("%w: version %04d (%s); this database was created by a different build "+
				"and cannot be used with this one", ErrChanged, m.Version, m.Name)
		}
	}
	return all[maxApplied:], nil
}
