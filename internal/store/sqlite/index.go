// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Koebes26/skopos/internal/store"
)

// IndexBacklog returns IDs of requests without an index entry of version.
// It walks the requests by ID from after on, so that a caller that keeps
// its place reads every request once.
func (s *Store) IndexBacklog(ctx context.Context, version int, after int64, limit int) ([]int64, error) {
	if version <= 0 || after < 0 || limit < 1 || limit > store.MaxListRequests {
		return nil, fmt.Errorf("%w: index version, place and limit", store.ErrInvalid)
	}
	rows, err := s.r.QueryContext(ctx, `SELECT r.id FROM requests r
		LEFT JOIN request_index i ON i.request_id = r.id
		WHERE r.id > ? AND (i.version IS NULL OR i.version <> ?)
		ORDER BY r.id LIMIT ?`, after, version, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// WriteIndex stores index entries in one transaction.
func (s *Store) WriteIndex(ctx context.Context, version int, entries []store.IndexEntry) error {
	if version <= 0 {
		return fmt.Errorf("%w: index version must be positive", store.ErrInvalid)
	}
	for i := range entries {
		if err := entries[i].Check(); err != nil {
			return fmt.Errorf("index entry %d: %w", i, err)
		}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for i := range entries {
			if err := writeIndexEntry(ctx, tx, version, &entries[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func writeIndexEntry(ctx context.Context, tx *sql.Tx, version int, e *store.IndexEntry) error {
	// The request may have been deleted since it was read; then
	// nothing is inserted and the entry is discarded.
	res, err := tx.ExecContext(ctx, `INSERT INTO request_index (request_id, version)
		SELECT id, ? FROM requests WHERE id = ?
		ON CONFLICT (request_id) DO UPDATE SET version = excluded.version`, version, e.RequestID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM request_codes WHERE request_id = ?", e.RequestID); err != nil {
		return err
	}
	for _, kc := range []struct {
		kind  string
		codes []string
	}{{"finding", e.Findings}, {"anomaly", e.Anomalies}} {
		for _, code := range kc.codes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO request_codes (request_id, kind, code) VALUES (?, ?, ?)
				ON CONFLICT DO NOTHING`, e.RequestID, kc.kind, code); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM request_text WHERE rowid = ?", e.RequestID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO request_text (rowid, head, body, body_decoded, body_decompressed)
		VALUES (?, ?, ?, ?, ?)`, e.RequestID, e.HeadText, e.BodyText, e.DecodedText, e.DecompressedText)
	return err
}

// CountRequests counts the requests above an ID, along the primary key.
func (s *Store) CountRequests(ctx context.Context, after int64) (int64, error) {
	var n int64
	err := s.r.QueryRowContext(ctx, "SELECT count(*) FROM requests WHERE id > ?", after).Scan(&n)
	return n, err
}
