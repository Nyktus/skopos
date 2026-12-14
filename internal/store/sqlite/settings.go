// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"

	"github.com/Koebes26/skopos/internal/store"
)

// Settings returns the settings of the instance. The migration creates
// their only row.
func (s *Store) Settings(ctx context.Context) (store.Settings, error) {
	var st store.Settings
	err := s.r.QueryRowContext(ctx, "SELECT ja4 FROM settings WHERE id = 1").Scan(&st.JA4)
	return st, err
}

// UpdateSettings replaces the settings.
func (s *Store) UpdateSettings(ctx context.Context, st store.Settings) (store.Settings, error) {
	var out store.Settings
	err := s.tx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "UPDATE settings SET ja4 = ? WHERE id = 1 RETURNING ja4", st.JA4).Scan(&out.JA4)
	})
	return out, err
}
