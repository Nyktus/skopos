// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"encoding/hex"
	"testing"

	"github.com/Nyktus/skopos/internal/store/migrate"
)

// released holds the SHA-256 of every migration that a release contains.
// Skopos refuses a database whose recorded checksum differs from the build,
// so a released migration must never change: a change of the schema is a
// new migration. Add a migration here when its first release is tagged.
var released = map[int]string{
	1: "0b9903525b5242604ed7f5d4f4075bc029dcdfb4122f79e6e77a1dad1ca73576",
}

// TestReleasedMigrationsNeverChange fails in the pull request that changes a
// released migration, instead of at the start of every instance that
// applied it.
func TestReleasedMigrationsNeverChange(t *testing.T) {
	t.Parallel()
	all, err := migrate.Load(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	have := map[int]string{}
	for _, m := range all {
		have[m.Version] = hex.EncodeToString(m.Checksum)
	}
	for version, want := range released {
		got, ok := have[version]
		switch {
		case !ok:
			t.Errorf("released migration %04d is missing", version)
		case got != want:
			t.Errorf("released migration %04d changed (SHA-256 %s, released %s); write a new migration instead", version, got, want)
		}
	}
}
