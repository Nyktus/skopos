// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"math"
	"net/netip"
	"sync"
	"time"
)

// Throttle limits sign-in attempts per client address with a token bucket.
// Every attempt with credentials takes a token, a successful one gives the
// address a fresh bucket. When the bucket is empty, the attempt is refused
// before the credentials are checked, so that a locked-out client learns
// nothing, not even a correct guess.
//
// The table of addresses is bounded. When it is full and no entry can be
// pruned, all new addresses share one bucket: an attacker who rotates
// addresses then slows down everyone without a bucket of their own, instead
// of evicting the buckets of the addresses it already used.
type Throttle struct {
	burst      float64
	interval   time.Duration
	maxEntries int
	now        func() time.Time

	mu        sync.Mutex
	entries   map[netip.Prefix]*bucket
	overflow  bucket
	lastPrune time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewThrottle allows burst attempts at once per client address and one more
// attempt every interval, for at most maxEntries addresses.
func NewThrottle(burst int, interval time.Duration, maxEntries int, now func() time.Time) *Throttle {
	if burst < 1 || interval <= 0 || maxEntries < 1 || now == nil {
		panic("auth: invalid throttle settings")
	}
	t := &Throttle{
		burst:      float64(burst),
		interval:   interval,
		maxEntries: maxEntries,
		now:        now,
		entries:    make(map[netip.Prefix]*bucket),
	}
	t.overflow = bucket{tokens: t.burst, last: now()}
	return t
}

// Take reserves one attempt for client. If none is left, it returns false and
// the time until the next attempt is allowed.
func (t *Throttle) Take(client netip.Prefix) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	b := t.bucketFor(client, now)
	t.refill(b, now)
	if b.tokens < 1 {
		missing := 1 - b.tokens
		wait := time.Duration(math.Ceil(missing * float64(t.interval)))
		return wait, false
	}
	b.tokens--
	return 0, true
}

// Reset gives client a full bucket after a successful sign-in.
func (t *Throttle) Reset(client netip.Prefix) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, client)
}

// Len returns the number of addresses with a bucket of their own.
func (t *Throttle) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}

func (t *Throttle) bucketFor(client netip.Prefix, now time.Time) *bucket {
	if b, ok := t.entries[client]; ok {
		return b
	}
	// Pruning walks the whole table. Doing it at most once per interval
	// keeps an attacker who rotates addresses from making every request
	// pay for it; no bucket refills faster than that anyway.
	if len(t.entries) >= t.maxEntries && now.Sub(t.lastPrune) >= t.interval {
		t.prune(now)
		t.lastPrune = now
	}
	if len(t.entries) >= t.maxEntries {
		return &t.overflow
	}
	b := &bucket{tokens: t.burst, last: now}
	t.entries[client] = b
	return b
}

// prune removes buckets that have refilled completely. They hold no
// information: a new bucket for the same address would look the same.
func (t *Throttle) prune(now time.Time) {
	for k, b := range t.entries {
		t.refill(b, now)
		if b.tokens >= t.burst {
			delete(t.entries, k)
		}
	}
}

func (t *Throttle) refill(b *bucket, now time.Time) {
	elapsed := now.Sub(b.last)
	if elapsed <= 0 {
		return
	}
	b.tokens = min(t.burst, b.tokens+float64(elapsed)/float64(t.interval))
	b.last = now
}

// ClientKey returns the address range that the throttle counts as one
// client for the peer net/http gives as remoteAddr, as AddrKey does. ok is
// false if remoteAddr is not an IP address with a port.
func ClientKey(remoteAddr string) (netip.Prefix, bool) {
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return netip.Prefix{}, false
	}
	return AddrKey(ap.Addr())
}

// AddrKey returns the address range that the throttle counts as one client:
// the IPv4 address, or the /64 network of an IPv6 address, because one IPv6
// host usually controls a whole /64.
func AddrKey(a netip.Addr) (netip.Prefix, bool) {
	ip := a.Unmap().WithZone("")
	bits := 32
	if ip.Is6() {
		bits = 64
	}
	p, err := ip.Prefix(bits)
	if err != nil {
		return netip.Prefix{}, false
	}
	return p, true
}
