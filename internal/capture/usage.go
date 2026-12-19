// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import "sync"

// Usage bounds the captured bytes in the store. It counts what the store
// holds and what requests on their way to it have reserved, so that a
// request is turned away before it is answered, not after it was queued.
type Usage struct {
	mu      sync.Mutex
	limit   int64
	stored  int64 // bytes in the store
	pending int64 // bytes reserved by requests that are not written yet
}

// NewUsage returns a usage with nothing stored.
func NewUsage(limit int64) *Usage {
	return &Usage{limit: limit}
}

// Reserve takes n bytes if they fit.
func (u *Usage) Reserve(n int64) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stored+u.pending+n > u.limit {
		return false
	}
	u.pending += n
	return true
}

// Cancel gives back n reserved bytes: a reservation that is not used, or
// the part of one that a request did not need.
func (u *Usage) Cancel(n int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.pending -= n
}

// Commit ends reservations of reserved bytes, of which written reached the
// store.
func (u *Usage) Commit(written, reserved int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.stored += written
	u.pending -= reserved
}

// SetStored replaces the bytes in the store by a fresh sum, after the store
// changed in other ways, such as deleted requests.
func (u *Usage) SetStored(n int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.stored = n
}

// Used returns the stored and reserved bytes.
func (u *Usage) Used() (stored, pending int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.stored, u.pending
}
