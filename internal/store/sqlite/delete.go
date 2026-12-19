// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Koebes26/skopos/internal/store"
)

// Bounds of one transaction that deletes requests. It holds the write lock,
// which the writer of the capture role waits for, and secure_delete
// overwrites every page it frees, so the bytes count as well as the rows.
// One request is always deleted whole, however large it is.
const (
	deleteStepRequests = 500
	deleteStepBytes    = 8 << 20
)

// DeleteRequests removes the requests with these IDs, in transactions of
// bounded size.
func (s *Store) DeleteRequests(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 || len(ids) > store.MaxListRequests {
		return 0, fmt.Errorf("%w: from 1 to %d requests can be deleted at a time", store.ErrInvalid, store.MaxListRequests)
	}
	for _, id := range ids {
		if id <= 0 {
			return 0, fmt.Errorf("%w: request IDs must be positive", store.ErrInvalid)
		}
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	return s.deleteSteps(ctx, "id IN (SELECT value FROM json_each(?))", string(list))
}

// EmptyGroup removes the requests a group holds when it is called. Requests
// that arrive while it runs stay, so that it ends however many arrive.
func (s *Store) EmptyGroup(ctx context.Context, id int64) (int64, error) {
	var newest int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := groupExists(ctx, tx, id); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT coalesce(max(id), 0) FROM requests WHERE group_id = ?", id).Scan(&newest)
	})
	if err != nil {
		return 0, err
	}
	return s.deleteSteps(ctx, "group_id = ? AND id <= ?", id, newest)
}

// deleteSteps deletes the requests that where selects, one transaction after
// the other, and returns how many are gone, also when it fails on the way.
// Between two transactions the writer gets its turn. where is a constant
// condition of this file.
func (s *Store) deleteSteps(ctx context.Context, where string, args ...any) (int64, error) {
	var removed int64
	for {
		var n int64
		err := s.tx(ctx, func(tx *sql.Tx) error {
			ids, err := deleteStep(ctx, tx, where, args...)
			if err != nil || len(ids) == 0 {
				return err
			}
			list, err := json.Marshal(ids)
			if err != nil {
				return err
			}
			// The schema removes body, index and codes with the request.
			res, err := tx.ExecContext(ctx, "DELETE FROM requests WHERE id IN (SELECT value FROM json_each(?))", string(list))
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			return err
		})
		if err != nil || n == 0 {
			return removed, err
		}
		removed += n
	}
}

// deleteStep picks the requests of one transaction, oldest first.
func deleteStep(ctx context.Context, tx *sql.Tx, where string, args ...any) ([]int64, error) {
	q := "SELECT id, length(head) + body_stored FROM requests WHERE " + where + " ORDER BY id LIMIT ?" //nolint:gosec // G202: where is a constant of this file, the values are bound
	rows, err := tx.QueryContext(ctx, q, append(args[:len(args):len(args)], deleteStepRequests)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked below
	var ids []int64
	for total := int64(0); total < deleteStepBytes && rows.Next(); {
		var id, size int64
		if err := rows.Scan(&id, &size); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		total += size
	}
	return ids, rows.Err()
}

// DeleteGroup removes a group; the schema removes its windows, requests and
// counts with it. The group is emptied step by step first, so that the last
// transaction finds only what arrived meanwhile.
func (s *Store) DeleteGroup(ctx context.Context, id int64) (int64, error) {
	removed, err := s.EmptyGroup(ctx, id)
	if err != nil {
		return removed, err
	}
	var rest int64
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM requests WHERE group_id = ?", id).Scan(&rest); err != nil {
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
		return removed, err
	}
	return removed + rest, nil
}

// Work of one step of Purge, in pages the merge writes.
const purgePages = 64

// tombstones is the lowest ID of a tombstone page in the data table of an
// FTS5 index: the pages of segment s start at s<<37, and its tombstones at
// those of segment s + 1<<16. FTS5 keeps a tombstone for every deleted row a
// segment still holds and drops it with the segment, so the index holds text
// of deleted requests exactly while there is one. The layout is part of the
// file format of SQLite; a test compares it with the bytes in the file.
const tombstones = int64(1) << (16 + 37)

// Purge does one step of removing what deleted requests left in the files.
//
// secure_delete overwrites rows, but FTS5 only marks the entries of a deleted
// row, and the text can be put together again from them: every sequence of
// three characters is kept with its position. They go when the segments that
// hold them are merged into a new one. FTS5 would do that on its own, inside
// the transaction that deletes and for seconds (its option deletemerge, which
// init turns off); here, each step is a short transaction.
func (s *Store) Purge(ctx context.Context) (store.PurgeState, error) {
	var left bool
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx,
			"SELECT EXISTS (SELECT 1 FROM request_text_data WHERE id >= ?)", tombstones).Scan(&left); err != nil || !left {
			return err
		}
		var indexed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM request_index)").Scan(&indexed); err != nil {
			return err
		}
		if !indexed {
			// Nothing to keep: dropping the index is faster than a merge
			// that reads all of it and writes nothing.
			_, err := tx.ExecContext(ctx, "INSERT INTO request_text (request_text) VALUES ('delete-all')")
			return err
		}
		// A positive number goes on with a merge that has begun. When it
		// finds none to go on with, a negative one starts a merge of every
		// segment. "Nothing to go on with" does not mean that the index is
		// clean: new segments, written meanwhile, can hold up a merge of
		// few segments. Only the tombstones tell.
		for _, pages := range []int{purgePages, -purgePages} {
			worked, err := merge(ctx, tx, pages)
			if err != nil || worked {
				return err
			}
		}
		return errors.New("the search index holds text of deleted requests, but finds nothing to merge")
	})
	if err != nil || left {
		return store.PurgeMore, err
	}
	done, err := s.truncateLog(ctx)
	if err != nil || !done {
		return store.PurgeBlocked, err
	}
	return store.PurgeDone, nil
}

// merge runs one step of merging the search index and reports whether there
// was anything to do: a step without work changes only the row of the
// command itself.
func merge(ctx context.Context, tx *sql.Tx, pages int) (bool, error) {
	var before, after int64
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&before); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO request_text (request_text, rank) VALUES ('merge', ?)", pages); err != nil {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return false, err
	}
	return after-before >= 2, nil
}

// truncateLog copies the write-ahead log into the database and empties it:
// until then, the database still holds the pages as they were before the
// deletion, and the log holds the deleted requests as they were written. It
// reports false when a reader is in the way. It does not wait for one,
// because the writer would wait with it.
func (s *Store) truncateLog(ctx context.Context) (done bool, err error) {
	conn, err := s.w.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		return false, err
	}
	defer func() {
		// The connection goes back to the pool, so this runs whatever
		// became of ctx.
		_, rerr := conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf("PRAGMA busy_timeout = %d", busyTimeout.Milliseconds()))
		err = errors.Join(err, rerr)
	}()
	var busy, log, copied int64
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &copied); err != nil {
		return false, err
	}
	return busy == 0, nil
}
