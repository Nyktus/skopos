// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Koebes26/skopos/internal/store"
)

// parkOffset moves positions out of the way while groups are renumbered.
// SQLite checks a UNIQUE constraint row by row, so positions cannot be
// swapped in one statement; they pass through this range, which no real
// position reaches, first.
const parkOffset = 1 << 40

// querier is what *sql.DB and *sql.Tx have in common for reading.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const groupColumns = `g.id, g.position, g.path_prefix, g.host, g.capture_limit,
	g.responder, g.response_status, g.response_headers, g.response_body, g.created_at,
	w.id, w.started_at, w.capture_limit, w.captured,
	l.id, l.started_at, l.stopped_at, l.stop_reason, l.capture_limit, l.captured`

// groupFrom joins each group with its open window, w, and with its newest
// window if that one is closed, l. Both are NULL for a group that never ran.
const groupFrom = ` FROM groups g
	LEFT JOIN capture_windows w ON w.group_id = g.id AND w.stopped_at IS NULL
	LEFT JOIN capture_windows l ON l.id = (SELECT max(m.id) FROM capture_windows m WHERE m.group_id = g.id)
		AND l.stopped_at IS NOT NULL`

// CreateGroup adds a stopped group above the first group on "/".
func (s *Store) CreateGroup(ctx context.Context, spec store.GroupSpec) (store.Group, error) {
	if err := spec.Check(); err != nil {
		return store.Group{}, err
	}
	headers, err := encodeHeaders(spec.Response.Headers)
	if err != nil {
		return store.Group{}, err
	}
	var g store.Group
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM groups").Scan(&n); err != nil {
			return err
		}
		if n >= store.MaxGroups {
			return fmt.Errorf("%w: at most %d groups", store.ErrConflict, store.MaxGroups)
		}
		var pos sql.NullInt64
		if spec.PathPrefix != "/" {
			if err := tx.QueryRowContext(ctx,
				"SELECT min(position) FROM groups WHERE path_prefix = '/'").Scan(&pos); err != nil {
				return err
			}
		}
		if !pos.Valid {
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM groups").Scan(&pos); err != nil {
				return err
			}
		}
		if err := shift(ctx, tx, pos.Int64, 1); err != nil {
			return err
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO groups
			(position, path_prefix, host, capture_limit, responder, response_status, response_headers, response_body, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			pos.Int64, spec.PathPrefix, spec.Host, spec.Limit, string(spec.Response.Responder),
			spec.Response.Status, headers, blob(spec.Response.Body), micros(s.now())).Scan(&id); err != nil {
			return err
		}
		g, err = group(ctx, tx, id)
		return err
	})
	return g, err
}

// shift moves every group at position from or later by delta.
func shift(ctx context.Context, tx *sql.Tx, from, delta int64) error {
	if _, err := tx.ExecContext(ctx,
		"UPDATE groups SET position = position + ? WHERE position >= ?", parkOffset, from); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		"UPDATE groups SET position = position - ? + ? WHERE position >= ?", parkOffset, delta, parkOffset)
	return err
}

// UpdateGroup changes the settings of a group.
func (s *Store) UpdateGroup(ctx context.Context, id int64, spec store.GroupSpec) (store.Group, error) {
	if err := spec.Check(); err != nil {
		return store.Group{}, err
	}
	headers, err := encodeHeaders(spec.Response.Headers)
	if err != nil {
		return store.Group{}, err
	}
	var g store.Group
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE groups SET path_prefix = ?, host = ?, capture_limit = ?,
			responder = ?, response_status = ?, response_headers = ?, response_body = ? WHERE id = ?`,
			spec.PathPrefix, spec.Host, spec.Limit, string(spec.Response.Responder),
			spec.Response.Status, headers, blob(spec.Response.Body), id)
		if err != nil {
			return err
		}
		if err := oneRow(res); err != nil {
			return err
		}
		g, err = group(ctx, tx, id)
		return err
	})
	return g, err
}

// DeleteGroup removes a group; the schema removes its windows, requests and
// counts with it. The requests are counted in the same transaction, so that
// the number is what was removed.
func (s *Store) DeleteGroup(ctx context.Context, id int64) (int64, error) {
	var removed int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM requests WHERE group_id = ?", id).Scan(&removed); err != nil {
			return err
		}
		var pos int64
		err := tx.QueryRowContext(ctx, "DELETE FROM groups WHERE id = ? RETURNING position", id).Scan(&pos)
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return err
		}
		return shift(ctx, tx, pos+1, -1)
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// GroupRequestCounts counts the requests of each group on the index
// requests_group, without reading a row.
func (s *Store) GroupRequestCounts(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.r.QueryContext(ctx, "SELECT group_id, count(*) FROM requests GROUP BY group_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	counts := map[int64]int64{}
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		counts[id] = n
	}
	return counts, rows.Err()
}

// Groups lists all groups in their order.
func (s *Store) Groups(ctx context.Context) ([]store.Group, error) {
	rows, err := s.r.QueryContext(ctx, "SELECT "+groupColumns+groupFrom+" ORDER BY g.position")
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	groups := []store.Group{}
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

// ReorderGroups puts the groups in the order of ids.
func (s *Store) ReorderGroups(ctx context.Context, ids []int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		existing, err := groupIDs(ctx, tx)
		if err != nil {
			return err
		}
		sorted := slices.Clone(ids)
		slices.Sort(sorted)
		if !slices.Equal(sorted, existing) {
			return fmt.Errorf("%w: the order must name every group exactly once", store.ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE groups SET position = position + ?", parkOffset); err != nil {
			return err
		}
		for i, id := range ids {
			if _, err := tx.ExecContext(ctx, "UPDATE groups SET position = ? WHERE id = ?", i, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func groupIDs(ctx context.Context, tx *sql.Tx) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id FROM groups ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// StartGroup opens a capture window unless one is open.
func (s *Store) StartGroup(ctx context.Context, id int64) (store.Window, error) {
	var w store.Window
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := groupExists(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO capture_windows (group_id, started_at, capture_limit)
			SELECT id, ?, capture_limit FROM groups WHERE id = ?
			ON CONFLICT (group_id) WHERE stopped_at IS NULL DO NOTHING`, micros(s.now()), id); err != nil {
			return err
		}
		var err error
		w, err = window(ctx, tx, "WHERE group_id = ? AND stopped_at IS NULL", id)
		return err
	})
	return w, err
}

// StopGroup closes the open window of a group.
func (s *Store) StopGroup(ctx context.Context, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := groupExists(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE capture_windows SET stopped_at = ?, stop_reason = 'manual'
			WHERE group_id = ? AND stopped_at IS NULL`, micros(s.now()), id)
		return err
	})
}

// StartAll opens a window for every stopped group.
func (s *Store) StartAll(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO capture_windows (group_id, started_at, capture_limit)
			SELECT id, ?, capture_limit FROM groups WHERE true
			ON CONFLICT (group_id) WHERE stopped_at IS NULL DO NOTHING`, micros(s.now()))
		return err
	})
}

// StopAll closes every open window.
func (s *Store) StopAll(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE capture_windows SET stopped_at = ?, stop_reason = 'manual'
			WHERE stopped_at IS NULL`, micros(s.now()))
		return err
	})
}

// Window returns a capture window.
func (s *Store) Window(ctx context.Context, id int64) (store.Window, error) {
	return window(ctx, s.r, "WHERE id = ?", id)
}

const windowColumns = "id, group_id, started_at, stopped_at, stop_reason, capture_limit, captured"

// window reads one window; where is a constant condition from this package.
func window(ctx context.Context, q querier, where string, args ...any) (store.Window, error) {
	var (
		w       store.Window
		started int64
		stopped sql.NullInt64
		reason  sql.NullString
	)
	err := q.QueryRowContext(ctx, "SELECT "+windowColumns+" FROM capture_windows "+where, args...).
		Scan(&w.ID, &w.GroupID, &started, &stopped, &reason, &w.Limit, &w.Captured)
	if errors.Is(err, sql.ErrNoRows) {
		return w, store.ErrNotFound
	}
	if err != nil {
		return w, err
	}
	w.StartedAt = fromMicros(started)
	w.StopReason = store.StopReason(reason.String)
	if stopped.Valid {
		w.StoppedAt = fromMicros(stopped.Int64)
	}
	return w, nil
}

func groupExists(ctx context.Context, tx *sql.Tx, id int64) error {
	var one int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM groups WHERE id = ?", id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	return err
}

func group(ctx context.Context, q querier, id int64) (store.Group, error) {
	g, err := scanGroup(q.QueryRowContext(ctx, "SELECT "+groupColumns+groupFrom+" WHERE g.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return g, store.ErrNotFound
	}
	return g, err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanGroup(sc scanner) (store.Group, error) {
	var (
		g         store.Group
		responder string
		headers   string
		created   int64
		wID       sql.NullInt64
		wStarted  sql.NullInt64
		wLimit    sql.NullInt64
		wCaptured sql.NullInt64
		lID       sql.NullInt64
		lStarted  sql.NullInt64
		lStopped  sql.NullInt64
		lReason   sql.NullString
		lLimit    sql.NullInt64
		lCaptured sql.NullInt64
	)
	// The window columns come from LEFT JOINs: the open window is NULL for
	// a stopped group, the last window for a running one.
	if err := sc.Scan(&g.ID, &g.Position, &g.PathPrefix, &g.Host, &g.Limit,
		&responder, &g.Response.Status, &headers, &g.Response.Body, &created,
		&wID, &wStarted, &wLimit, &wCaptured,
		&lID, &lStarted, &lStopped, &lReason, &lLimit, &lCaptured); err != nil {
		return g, err
	}
	g.Response.Responder = store.Responder(responder)
	g.CreatedAt = fromMicros(created)
	if lID.Valid {
		g.LastWindow = &store.Window{
			ID: lID.Int64, GroupID: g.ID, StartedAt: fromMicros(lStarted.Int64), StoppedAt: fromMicros(lStopped.Int64),
			StopReason: store.StopReason(lReason.String), Limit: int(lLimit.Int64), Captured: int(lCaptured.Int64),
		}
	}
	var err error
	if g.Response.Headers, err = decodeHeaders(headers); err != nil {
		return g, fmt.Errorf("group %d: %w", g.ID, err)
	}
	if wID.Valid {
		g.Window = &store.Window{
			ID: wID.Int64, GroupID: g.ID, StartedAt: fromMicros(wStarted.Int64),
			Limit: int(wLimit.Int64), Captured: int(wCaptured.Int64),
		}
	}
	return g, nil
}

// encodeHeaders stores headers as a JSON array of [name, value] pairs, which
// keeps their order and duplicates.
func encodeHeaders(hs []store.Header) (string, error) {
	pairs := make([][2]string, 0, len(hs))
	for _, h := range hs {
		pairs = append(pairs, [2]string{h.Name, h.Value})
	}
	b, err := json.Marshal(pairs)
	if err != nil {
		return "", fmt.Errorf("%w: response headers: %w", store.ErrInvalid, err)
	}
	return string(b), nil
}

func decodeHeaders(s string) ([]store.Header, error) {
	var pairs [][2]string
	if err := json.Unmarshal([]byte(s), &pairs); err != nil {
		return nil, fmt.Errorf("response headers: %w", err)
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	hs := make([]store.Header, 0, len(pairs))
	for _, p := range pairs {
		hs = append(hs, store.Header{Name: p[0], Value: p[1]})
	}
	return hs, nil
}

func oneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// blob makes sure that an empty value is stored as an empty BLOB, not NULL.
func blob(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

// nullBlob stores nil as NULL and anything else, empty included, as a BLOB.
func nullBlob(b []byte) any {
	if b == nil {
		return nil
	}
	return b
}

// nullText stores an empty string as NULL, for columns where empty means
// absent.
func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}
