// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import (
	"sync"
	"time"

	"github.com/Koebes26/skopos/internal/store"
)

// Drops counts requests that were not recorded, by reason and group, until
// the writer takes the counts into the next batch. Counting never waits for
// the store.
type Drops struct {
	now func() time.Time
	mu  sync.Mutex
	m   map[dropKey]*store.Drop
}

type dropKey struct {
	reason store.DropReason
	group  int64
}

// NewDrops returns empty counts. now returns the time of a request; nil
// means time.Now.
func NewDrops(now func() time.Time) *Drops {
	if now == nil {
		now = time.Now
	}
	return &Drops{now: now, m: map[dropKey]*store.Drop{}}
}

// Add counts one request. group is 0 for reasons without a group.
func (d *Drops) Add(reason store.DropReason, group int64) {
	at := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.add(store.Drop{Reason: reason, GroupID: group, Count: 1, At: at})
}

func (d *Drops) add(x store.Drop) {
	k := dropKey{x.Reason, x.GroupID}
	e := d.m[k]
	if e == nil {
		e = &store.Drop{Reason: x.Reason, GroupID: x.GroupID}
		d.m[k] = e
	}
	e.Count += x.Count
	if x.At.After(e.At) {
		e.At = x.At
	}
}

// Take returns the counts and starts again from zero.
func (d *Drops) Take() []store.Drop {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.m) == 0 {
		return nil
	}
	out := make([]store.Drop, 0, len(d.m))
	for _, e := range d.m {
		out = append(out, *e)
	}
	clear(d.m)
	return out
}

// Restore adds counts back that could not be written, so that the next
// batch carries them. The map holds one entry per reason and group, so it
// stays small however often a write fails.
func (d *Drops) Restore(drops []store.Drop) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, x := range drops {
		d.add(x)
	}
}
