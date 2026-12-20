// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package indexer analyzes stored requests after they were written and keeps
// what the list filters and searches by: the codes of findings and anomalies
// and the text of the search. It runs apart from the writer of the capture
// role, so that the analysis never slows down capturing, and it analyzes
// stored requests again when the analysis changes. After a deletion, it also
// has the store purge what the deleted requests left behind.
package indexer

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/Koebes26/skopos/internal/analysis"
	"github.com/Koebes26/skopos/internal/store"
)

// Bounds of the work in one transaction. A transaction holds the write lock
// of the store, which the writer of the capture role waits for, so it stays
// small: a batch of requests, or fewer once their text adds up.
const (
	batchRequests = 32
	batchText     = 1 << 20
)

// retryAfter is the pause after a failure of the store; tests shorten it.
var retryAfter = 5 * time.Second

// purgeRetry is the pause before the next step of a purge that a reader of
// the store is in the way of; tests shorten it.
var purgeRetry = time.Second

// maxPurgeRetry bounds the growing pause between purges that fail.
const maxPurgeRetry = 5 * time.Minute

// Options configure an Indexer.
type Options struct {
	Store store.Store
	// Version is the version of what Derive returns.
	Version int
	// Derive analyzes one request.
	Derive func(store.Request) store.IndexEntry
	// Indexed is called after every batch that was written, so that views
	// of the list can load again; nil means nobody is told.
	Indexed func()
	Logger  *slog.Logger
}

// Indexer analyzes stored requests in the order of their IDs.
type Indexer struct {
	opts Options
	wake chan struct{}
	// purge is set while the store may hold remains of deleted requests.
	purge atomic.Bool
	// done is the highest ID up to which every request is indexed or gone.
	done atomic.Int64
	// started is set once the first look at the backlog has placed done.
	started atomic.Bool
}

// New returns an Indexer; Run starts it.
func New(opts Options) *Indexer {
	if opts.Store == nil || opts.Derive == nil || opts.Logger == nil || opts.Version <= 0 {
		panic("indexer: store, derive, logger and a version are required")
	}
	x := &Indexer{opts: opts, wake: make(chan struct{}, 1)}
	// The process before may have stopped before it was done.
	x.purge.Store(true)
	return x
}

// Purge tells the indexer that requests were deleted. It never blocks.
func (x *Indexer) Purge() {
	x.purge.Store(true)
	x.Wake()
}

// Wake tells the indexer that requests were stored. It never blocks.
func (x *Indexer) Wake() {
	select {
	case x.wake <- struct{}{}:
	default:
	}
}

// Pending returns how many stored requests wait for the analysis. Before
// the first look at the backlog it counts every request.
func (x *Indexer) Pending(ctx context.Context) (int64, error) {
	return x.opts.Store.CountRequests(ctx, x.done.Load())
}

// Run indexes the backlog, then whatever Wake announces, until ctx ends. It
// takes turns between a batch of the backlog and a step of a purge, so that
// neither waits for the end of the other: a backlog can be long, or grow as
// fast as it is worked off.
func (x *Indexer) Run(ctx context.Context) {
	var (
		backlog  = true // the backlog may hold something
		indexAt  time.Time
		purgeAt  time.Time
		failures int // of the purge, in a row
	)
	for {
		select {
		case <-x.wake:
			backlog = true
		default:
		}
		if backlog && !time.Now().Before(indexAt) {
			more, err := x.batch(ctx)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				x.opts.Logger.LogAttrs(ctx, slog.LevelError, "analysis of stored requests failed; trying again",
					slog.String("error", err.Error()))
				indexAt = time.Now().Add(retryAfter)
			default:
				backlog = more
			}
		}
		if x.purge.Load() && !time.Now().Before(purgeAt) {
			pause, err := x.purgeStep(ctx)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				// What was deleted is still in the files, so this never
				// gives up, but a failure that lasts does not fill the log.
				pause = min(retryAfter<<min(failures, 10), maxPurgeRetry)
				failures++
				x.opts.Logger.LogAttrs(ctx, slog.LevelError, "removing the remains of deleted requests failed; trying again",
					slog.String("error", err.Error()), slog.Duration("after", pause))
			default:
				failures = 0
			}
			purgeAt = time.Now().Add(pause)
		}

		// Sleep until something is due; without a timer when nothing is.
		var due <-chan time.Time
		next, waiting := time.Time{}, false
		if backlog {
			next, waiting = indexAt, true
		}
		if x.purge.Load() && (!waiting || purgeAt.Before(next)) {
			next, waiting = purgeAt, true
		}
		if waiting {
			wait := time.Until(next)
			if wait <= 0 {
				continue
			}
			due = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-x.wake:
			backlog = true
		case <-due:
		}
	}
}

// purgeStep lets the store do one step and returns how long to wait before
// the next one.
func (x *Indexer) purgeStep(ctx context.Context) (time.Duration, error) {
	// Cleared before the step: a deletion during it sets it again.
	x.purge.Store(false)
	state, err := x.opts.Store.Purge(ctx)
	if err == nil && state == store.PurgeDone {
		return 0, nil
	}
	x.purge.Store(true)
	if state == store.PurgeBlocked {
		return purgeRetry, err
	}
	return 0, err
}

// batch indexes the next requests that are due and reports whether there
// were any.
func (x *Indexer) batch(ctx context.Context) (bool, error) {
	// The newest request is read before the backlog: when nothing is due,
	// every request up to it is indexed. Read after, it could be a request
	// that arrived in between and was never looked at.
	var newest int64
	if !x.started.Load() {
		list, err := x.opts.Store.Requests(ctx, store.RequestFilter{Limit: 1})
		if err != nil {
			return false, err
		}
		if len(list) > 0 {
			newest = list[0].ID
		}
	}
	ids, err := x.opts.Store.IndexBacklog(ctx, x.opts.Version, x.done.Load(), batchRequests)
	if err != nil {
		return false, err
	}
	if len(ids) == 0 {
		if !x.started.Load() {
			// Pending must not count requests that were indexed before the
			// start.
			x.done.Store(max(x.done.Load(), newest))
			x.started.Store(true)
		}
		return false, nil
	}
	// Every request between done and the first due one is indexed.
	x.done.Store(ids[0] - 1)
	x.started.Store(true)
	return true, x.index(ctx, ids)
}

// index analyzes the requests and writes their entries in transactions of
// bounded size. done moves past a batch only once it is written.
func (x *Indexer) index(ctx context.Context, ids []int64) error {
	var (
		batch []store.IndexEntry
		text  int
		last  int64
	)
	flush := func() error {
		if len(batch) > 0 {
			if err := x.opts.Store.WriteIndex(ctx, x.opts.Version, batch); err != nil {
				return err
			}
			if x.opts.Indexed != nil {
				x.opts.Indexed()
			}
		}
		x.done.Store(last)
		batch, text = batch[:0], 0
		return nil
	}
	for _, id := range ids {
		req, err := x.opts.Store.Request(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			// Deleted since the backlog was read.
		case err != nil:
			return err
		default:
			e := x.derive(ctx, req)
			batch = append(batch, e)
			text += len(e.HeadText) + len(e.BodyText) + len(e.DecodedText) + len(e.DecompressedText)
		}
		last = id
		if text >= batchText {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// derive analyzes one request. A request that makes the analysis fail is
// recorded with the code analysis_failed and without text, so that one
// hostile request neither stops the process nor stays first in the backlog
// for ever.
func (x *Indexer) derive(ctx context.Context, req store.Request) (e store.IndexEntry) {
	defer func() {
		if recover() != nil {
			x.opts.Logger.LogAttrs(ctx, slog.LevelError, "analysis of a stored request failed",
				slog.Int64("request", req.ID))
			e = store.IndexEntry{RequestID: req.ID, Findings: []string{analysis.CodeFailed}}
		}
	}()
	return x.opts.Derive(req)
}
