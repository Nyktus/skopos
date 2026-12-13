// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/Koebes26/skopos/internal/store"
)

// Loader reads the groups in their order. store.Store satisfies it.
type Loader interface {
	Groups(ctx context.Context) ([]store.Group, error)
}

// Router decides for each request which group takes it and whether that
// group records it. It works on a snapshot of the groups in memory, so that
// the decision never waits for the store. The count of each open capture
// window lives here too: a request reserves its place before it is
// answered, and the store counts again when it writes the request, as a
// last guard.
//
// The snapshot is replaced by Reload after every change to the groups. The
// counts of windows that stay open survive a reload, because the store
// learns of a reserved place only when the request is written.
type Router struct {
	load Loader
	mu   sync.Mutex // serializes Reload, so that the last snapshot is the newest
	snap atomic.Pointer[snapshot]
}

type snapshot struct {
	entries []entry
	windows map[int64]*slot
}

type entry struct {
	id        int64
	prefix    string
	host      string
	responder Responder
	// slot is the open capture window, nil when the group is stopped.
	slot *slot
	// full means that the group stopped at its limit.
	full bool
}

// slot counts the places of one capture window.
type slot struct {
	window int64
	limit  int64
	used   atomic.Int64
}

func (s *slot) reserve() bool {
	for {
		n := s.used.Load()
		if n >= s.limit {
			return false
		}
		if s.used.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func (s *slot) release() {
	for {
		n := s.used.Load()
		if n <= 0 || s.used.CompareAndSwap(n, n-1) {
			return
		}
	}
}

// NewRouter loads the groups and returns a router for them.
func NewRouter(ctx context.Context, load Loader) (*Router, error) {
	r := &Router{load: load}
	if err := r.Reload(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// Reload reads the groups again and replaces the snapshot. On an error the
// previous snapshot stays in use.
func (r *Router) Reload(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	groups, err := r.load.Groups(ctx)
	if err != nil {
		return fmt.Errorf("load groups: %w", err)
	}
	var old map[int64]*slot
	if prev := r.snap.Load(); prev != nil {
		old = prev.windows
	}
	next := &snapshot{entries: make([]entry, 0, len(groups)), windows: map[int64]*slot{}}
	for _, g := range groups {
		resp, err := NewResponder(g.Response)
		if err != nil {
			return fmt.Errorf("group %d: %w", g.ID, err)
		}
		e := entry{
			id: g.ID, prefix: g.PathPrefix, host: g.Host, responder: resp,
			full: g.LastStop() == store.StopLimit,
		}
		if w := g.Window; w != nil {
			s := old[w.ID]
			if s == nil {
				s = &slot{window: w.ID, limit: int64(w.Limit)}
				s.used.Store(int64(w.Captured))
			}
			e.slot = s
			next.windows[w.ID] = s
		}
		next.entries = append(next.entries, e)
	}
	r.snap.Store(next)
	return nil
}

// Decision is what the router decided about one request.
type Decision struct {
	// Path is the path the request was matched by, nil if the target has
	// none.
	Path []byte
	// Group is the group that matched, 0 if none did.
	Group int64
	// Window is the capture window that records the request, 0 if the
	// request is not recorded.
	Window int64
	// Drop says why the request is not recorded; empty if it is.
	Drop store.DropReason
	// Responder answers a recorded request; nil if it is not recorded,
	// which means the identical 404.
	Responder Responder

	slot *slot
}

// Recorded reports whether the request has a place in a capture window.
func (d *Decision) Recorded() bool {
	return d.slot != nil
}

// Release gives the place of a recorded request back, for a request that
// could not be handed to the store after all. It does nothing for a
// request that was not recorded, and nothing the second time.
func (d *Decision) Release() {
	if d.slot != nil {
		d.slot.release()
		d.slot = nil
	}
}

// Route decides about a request from its target and Host header as they
// arrived on a listener of scheme. The first group in the order that matches takes the request,
// whether it runs or not: a stopped group does not pass the request on.
// A request to a group that reached its limit counts as limit_reached, both
// while its window is still open here and after the store closed it, so
// that the reason does not depend on when the store wrote the batch.
func (r *Router) Route(target, hostHeader []byte, scheme Scheme) Decision {
	path, host := ParseTarget(target, hostHeader, scheme)
	d := Decision{Path: path, Drop: store.DropNoGroup}
	// One snapshot for the whole decision, even if a reload replaces it
	// meanwhile.
	snap := r.snap.Load()
	for i := range snap.entries {
		e := &snap.entries[i]
		if !matches(e.prefix, e.host, path, host) {
			continue
		}
		d.Group = e.id
		switch {
		case e.slot == nil && e.full:
			d.Drop = store.DropLimitReached
		case e.slot == nil:
			d.Drop = store.DropGroupStopped
		case !e.slot.reserve():
			d.Drop = store.DropLimitReached
		default:
			d.Window, d.Drop, d.Responder, d.slot = e.slot.window, "", e.responder, e.slot
		}
		return d
	}
	return d
}
