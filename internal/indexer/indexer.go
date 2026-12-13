// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package indexer analyzes stored requests after they were written and keeps
// what the list filters and searches by: the codes of findings and anomalies
// and the text of the search. It runs apart from the writer of the capture
// role, so that the analysis never slows down capturing, and it analyzes
// stored requests again when the analysis changes.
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
	return &Indexer{opts: opts, wake: make(chan struct{}, 1)}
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

// Run indexes the backlog, then whatever Wake announces, until ctx ends.
func (x *Indexer) Run(ctx context.Context) {
	for {
		if err := x.catchUp(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			x.opts.Logger.LogAttrs(ctx, slog.LevelError, "analysis of stored requests failed; trying again",
				slog.String("error", err.Error()))
			select {
			case <-ctx.Done():
				return
			case <-time.After(retryAfter):
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-x.wake:
		}
	}
}

// catchUp indexes every request that is due, batch by batch.
func (x *Indexer) catchUp(ctx context.Context) error {
	for ctx.Err() == nil {
		// The newest request is read before the backlog: when nothing is
		// due, every request up to it is indexed. Read after, it could be
		// a request that arrived in between and was never looked at.
		var newest int64
		if !x.started.Load() {
			list, err := x.opts.Store.Requests(ctx, store.RequestFilter{Limit: 1})
			if err != nil {
				return err
			}
			if len(list) > 0 {
				newest = list[0].ID
			}
		}
		ids, err := x.opts.Store.IndexBacklog(ctx, x.opts.Version, x.done.Load(), batchRequests)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			if !x.started.Load() {
				// Pending must not count requests that were indexed
				// before the start.
				x.done.Store(max(x.done.Load(), newest))
				x.started.Store(true)
			}
			return nil
		}
		// Every request between done and the first due one is indexed.
		x.done.Store(ids[0] - 1)
		x.started.Store(true)
		if err := x.index(ctx, ids); err != nil {
			return err
		}
	}
	return ctx.Err()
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
			// Deleted with its group since the backlog was read.
		case err != nil:
			return err
		default:
			e := x.derive(ctx, req)
			batch = append(batch, e)
			text += len(e.HeadText) + len(e.BodyText) + len(e.DecodedText)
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
