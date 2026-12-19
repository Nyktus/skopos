// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package events tells the web UI that something changed, so that it loads
// again instead of asking on a timer. An event names only the kinds of data
// that changed, never the data itself: the UI reads the data through the
// API, and the stream carries no captured byte and reads nothing from the
// store.
//
// The hub is fed in the process: the capture role after every batch it
// wrote, the group service after every change. Separate processes will feed
// it from the database instead; the stream stays the same.
package events

import (
	"strings"
	"sync"
)

// Kind is a set of kinds of data that changed.
type Kind uint8

// The kinds of data that change. Groups covers everything a change of the
// groups through the API touches, and every deletion of requests, alone or
// with their group. The counts of a capture window and its stop at the limit change
// with every stored request and come with Requests, so that a view of the
// list is not read again for each of them.
const (
	Requests Kind = 1 << iota
	Groups
	Status

	all = Requests | Groups | Status
)

// json writes k as a JSON array of names in a fixed order.
func (k Kind) json() string {
	var names []string
	for _, n := range []struct {
		k    Kind
		name string
	}{{Requests, "requests"}, {Groups, "groups"}, {Status, "status"}} {
		if k&n.k != 0 {
			names = append(names, `"`+n.name+`"`)
		}
	}
	return "[" + strings.Join(names, ",") + "]"
}

// Hub hands changes to every open stream. Each stream keeps one set of
// pending kinds and a signal with room for one wake-up, so that a slow
// stream costs the same memory as a fast one: changes it has not sent yet
// merge into the set instead of queueing up.
type Hub struct {
	max    int
	mu     sync.Mutex
	subs   map[*sub]struct{}
	closed bool
	done   chan struct{}
}

// NewHub returns a hub that allows at most maxStreams open streams.
func NewHub(maxStreams int) *Hub {
	if maxStreams <= 0 {
		panic("events: maxStreams must be positive")
	}
	return &Hub{max: maxStreams, subs: make(map[*sub]struct{}), done: make(chan struct{})}
}

type sub struct {
	hub     *Hub
	pending Kind // guarded by hub.mu
	wake    chan struct{}
}

// Publish records that the kinds in k changed. It never blocks.
func (h *Hub) Publish(k Kind) {
	k &= all
	if k == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		s.pending |= k
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// subscribe opens a stream. It returns nil when the limit is reached or the
// hub is closed.
func (h *Hub) subscribe() *sub {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subs) >= h.max {
		return nil
	}
	s := &sub{hub: h, wake: make(chan struct{}, 1)}
	h.subs[s] = struct{}{}
	return s
}

// take returns the pending kinds and clears them.
func (s *sub) take() Kind {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	k := s.pending
	s.pending = 0
	return k
}

func (s *sub) close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	delete(s.hub.subs, s)
}

// Streams returns the number of open streams.
func (h *Hub) Streams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Close ends every stream and refuses new ones. A server calls it when it
// shuts down, because a stream never becomes idle on its own and would hold
// the shutdown until its deadline.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		close(h.done)
	}
}
