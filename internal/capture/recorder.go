// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Koebes26/skopos/internal/store"
)

// Batching of the writer. A batch is written when it holds batchSize
// requests or when flushInterval has passed, whichever comes first, so that
// a request reaches the store within about flushInterval and a burst costs
// few transactions.
const (
	batchSize     = 100
	flushInterval = 100 * time.Millisecond
	// writeTimeout bounds one write, so that a stuck database cannot stop
	// the writer for good.
	writeTimeout = 30 * time.Second
)

// Writer is the part of the store the recorder needs.
type Writer interface {
	WriteBatch(ctx context.Context, b store.Batch) ([]int64, error)
	StoredBytes(ctx context.Context) (int64, error)
}

// Recorder hands captured requests to the store. Nothing waits for it: a
// request reserves its place in the queue before its body is read, so that
// a request that does not fit is turned away on the same path as every
// other request that is not recorded. The queue is bounded by count and by
// bytes. One goroutine writes it in batches, together with the counts of
// requests that were not recorded.
type Recorder struct {
	st       Writer
	usage    *Usage
	drops    *Drops
	logger   *slog.Logger
	queue    chan entry
	maxBytes int64
	queued   atomic.Int64 // bytes reserved, queued or in the batch being written
	places   atomic.Int64 // places reserved or queued; the channel never holds more
	closing  atomic.Bool
	writeMu  sync.Mutex // a fresh sum of the store never overlaps a write
	stop     chan struct{}
	done     chan struct{}
	interval time.Duration
	written  func(stored, counted bool)
}

type entry struct {
	req  store.Request
	size int64
}

// RecorderOptions configure a recorder.
type RecorderOptions struct {
	QueueSize     int
	QueueMaxBytes int64
	// FlushInterval is for tests; 0 means 100ms.
	FlushInterval time.Duration
	// Written, if set, runs after every batch the store took: stored
	// tells whether requests were stored, counted whether counts of
	// requests that were not recorded changed. It must not block.
	Written func(stored, counted bool)
}

// NewRecorder sums what the store holds and returns a recorder that is
// ready to accept requests. Run starts the writer.
func NewRecorder(ctx context.Context, st Writer, usage *Usage, drops *Drops, opts RecorderOptions, logger *slog.Logger) (*Recorder, error) {
	if opts.QueueSize <= 0 || opts.QueueMaxBytes <= 0 {
		return nil, errors.New("capture: queue size and bytes must be set")
	}
	interval := opts.FlushInterval
	if interval <= 0 {
		interval = flushInterval
	}
	r := &Recorder{
		st: st, usage: usage, drops: drops, logger: logger,
		queue: make(chan entry, opts.QueueSize), maxBytes: opts.QueueMaxBytes,
		stop: make(chan struct{}), done: make(chan struct{}), interval: interval, written: opts.Written,
	}
	if err := r.Resync(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// Reserve takes a place in the queue for a request of at most size bytes.
// It returns false if the queue has no place or no room for the bytes, or
// the recorder is closing.
func (r *Recorder) Reserve(size int64) bool {
	if r.closing.Load() {
		return false
	}
	if r.places.Add(1) > int64(cap(r.queue)) {
		r.places.Add(-1)
		return false
	}
	if r.queued.Add(size) > r.maxBytes {
		r.queued.Add(-size)
		r.places.Add(-1)
		return false
	}
	return true
}

// Cancel gives back a reservation of size bytes that is not used.
func (r *Recorder) Cancel(size int64) {
	r.queued.Add(-size)
	r.places.Add(-1)
}

// Commit queues a request that reserved reserved bytes and has size bytes.
// It never blocks: the reservation holds a place in the channel.
func (r *Recorder) Commit(req store.Request, reserved, size int64) {
	r.queued.Add(size - reserved)
	r.queue <- entry{req: req, size: size}
}

// take receives an entry and frees its place for the next reservation.
func (r *Recorder) take(e entry) entry {
	r.places.Add(-1)
	return e
}

// Resync sums the bytes the store holds again, after a change that the
// writer did not make, such as deleted requests.
func (r *Recorder) Resync(ctx context.Context) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	n, err := r.st.StoredBytes(ctx)
	if err != nil {
		return fmt.Errorf("sum stored bytes: %w", err)
	}
	r.usage.SetStored(n)
	return nil
}

// Run writes queued requests until Close. It returns after the queue is
// written. Writes do not end with ctx, so that the queue is still written
// after a shutdown began; each is bounded by its own timeout.
func (r *Recorder) Run(ctx context.Context) {
	defer close(r.done)
	ctx = context.WithoutCancel(ctx)
	tick := time.NewTicker(r.interval)
	defer tick.Stop()
	batch := make([]entry, 0, batchSize)
	for {
		select {
		case e := <-r.queue:
			batch = append(batch, r.take(e))
			if len(batch) >= batchSize {
				batch = r.write(ctx, batch)
			}
		case <-tick.C:
			batch = r.write(ctx, batch)
		case <-r.stop:
			for {
				select {
				case e := <-r.queue:
					batch = append(batch, r.take(e))
					if len(batch) >= batchSize {
						batch = r.write(ctx, batch)
					}
				default:
					r.write(ctx, batch)
					return
				}
			}
		}
	}
}

// Close stops taking requests, waits until the writer has written the queue
// and the counts, and returns. It gives up when ctx ends.
func (r *Recorder) Close(ctx context.Context) error {
	if r.closing.CompareAndSwap(false, true) {
		close(r.stop)
	}
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("capture: the queue was not written: %w", ctx.Err())
	}
}

// write stores a batch with the counts of dropped requests and returns the
// emptied batch for reuse.
func (r *Recorder) write(ctx context.Context, batch []entry) []entry {
	drops := r.drops.Take()
	if len(batch) == 0 && len(drops) == 0 {
		return batch
	}
	reqs := make([]store.Request, len(batch))
	var reserved int64
	for i, e := range batch {
		reqs[i] = e.req
		reserved += e.size
	}

	r.writeMu.Lock()
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	ids, err := r.st.WriteBatch(wctx, store.Batch{Requests: reqs, Drops: drops})
	cancel()
	var written int64
	stored := 0
	if err == nil {
		for i, id := range ids {
			if id != 0 && i < len(batch) {
				written += batch[i].size
				stored++
			}
		}
	}
	r.usage.Commit(written, reserved)
	r.writeMu.Unlock()
	r.queued.Add(-reserved)
	if err == nil && r.written != nil {
		// A request the store did not keep was counted as beyond its
		// limit, so any request in the batch changes the counts.
		r.written(stored > 0, len(drops) > 0 || stored < len(batch))
	}

	if err != nil {
		// The counts go into the next batch; the requests are lost and
		// counted as such, by group. Retrying them would let a broken
		// database fill the memory.
		for _, e := range batch {
			// A count the store refuses would fail every later batch;
			// a recorded request always has a group and a time, so this
			// only guards against a bug elsewhere.
			if e.req.GroupID > 0 && !e.req.ReceivedAt.IsZero() {
				drops = append(drops, store.Drop{Reason: store.DropStoreError, GroupID: e.req.GroupID, Count: 1, At: e.req.ReceivedAt})
			}
		}
		r.drops.Restore(drops)
		r.logger.LogAttrs(ctx, slog.LevelError, "writing captured requests failed",
			slog.Int("lost", len(batch)), slog.String("error", err.Error()))
	}
	clear(batch)
	return batch[:0]
}
