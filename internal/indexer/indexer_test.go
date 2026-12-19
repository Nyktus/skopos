// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package indexer

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/sqlite"
	"github.com/Koebes26/skopos/internal/store/storetest"
)

// spy wraps a store to count and break writes of the index.
type spy struct {
	store.Store
	mu      sync.Mutex
	writes  [][]store.IndexEntry
	fail    int // the next fail writes fail
	missing map[int64]bool
	// purge, if set, answers Purge instead of the store; purges counts
	// the calls.
	purge  func(call int) (store.PurgeState, error)
	purges int
}

func (s *spy) Purge(ctx context.Context) (store.PurgeState, error) {
	s.mu.Lock()
	s.purges++
	n, f := s.purges, s.purge
	s.mu.Unlock()
	if f == nil {
		return s.Store.Purge(ctx)
	}
	return f(n)
}

// waitPurges waits for the n-th call of Purge.
func (f *fixture) waitPurges(n int) {
	f.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		f.st.mu.Lock()
		got := f.st.purges
		f.st.mu.Unlock()
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("%d steps of purging, want %d", got, n)
		}
		time.Sleep(time.Millisecond)
	}
}

func (s *spy) WriteIndex(ctx context.Context, version int, entries []store.IndexEntry) error {
	s.mu.Lock()
	if s.fail > 0 {
		s.fail--
		s.mu.Unlock()
		return errors.New("disk full")
	}
	s.writes = append(s.writes, append([]store.IndexEntry(nil), entries...))
	s.mu.Unlock()
	return s.Store.WriteIndex(ctx, version, entries)
}

func (s *spy) Request(ctx context.Context, id int64) (store.Request, error) {
	s.mu.Lock()
	gone := s.missing[id]
	s.mu.Unlock()
	if gone {
		return store.Request{}, store.ErrNotFound
	}
	return s.Store.Request(ctx, id)
}

type fixture struct {
	t  *testing.T
	st *spy
	w  store.Window
	n  int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(t.Context(), sqlite.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	spec := storetest.Spec("/a")
	spec.Limit = store.MaxLimit
	g, err := st.CreateGroup(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.StartGroup(t.Context(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, st: &spy{Store: st, missing: map[int64]bool{}}, w: w}
}

func (f *fixture) write(n int) []int64 {
	f.t.Helper()
	var reqs []store.Request
	for range n {
		f.n++
		reqs = append(reqs, storetest.Req(f.w, time.Now(), f.n))
	}
	ids, err := f.st.WriteBatch(f.t.Context(), store.Batch{Requests: reqs})
	if err != nil {
		f.t.Fatal(err)
	}
	return ids
}

// derive marks each request with a code and its head as text.
func derive(r store.Request) store.IndexEntry {
	return store.IndexEntry{RequestID: r.ID, Findings: []string{"seen"}, HeadText: strings.ToLower(string(r.Head[:5]))}
}

func (f *fixture) start(version int, d func(store.Request) store.IndexEntry, indexed func()) (*Indexer, func()) {
	x := New(Options{Store: f.st, Version: version, Derive: d, Indexed: indexed, Logger: slog.New(slog.NewTextHandler(testWriter{f.t}, nil))})
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		x.Run(ctx)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			f.t.Fatal("Run did not return")
		}
	}
	f.t.Cleanup(stop)
	return x, stop
}

// testWriter sends the log of the indexer to the test.
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

// waitPending waits until the indexer reports no pending requests. It gives
// up when the number stops falling, not after a fixed time: indexing large
// text with the race detector on a busy machine is slow, but never stands
// still.
func waitPending(t *testing.T, x *Indexer) {
	t.Helper()
	const patience = 30 * time.Second
	deadline := time.Now().Add(patience)
	last := int64(-1)
	for {
		n, err := x.Pending(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
		if last < 0 || n < last {
			last, deadline = n, time.Now().Add(patience)
		}
		if time.Now().After(deadline) {
			t.Fatalf("pending = %d and not falling, want 0", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fixture) versions() map[int64]int {
	f.t.Helper()
	list, err := f.st.Requests(f.t.Context(), store.RequestFilter{Limit: 100})
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[int64]int{}
	for _, r := range list {
		out[r.ID] = r.IndexVersion
	}
	return out
}

func TestIndexesBacklogAndNewRequests(t *testing.T) {
	f := newFixture(t)
	first := f.write(3)
	var told atomic.Int32
	x, _ := f.start(7, derive, func() { told.Add(1) })
	waitPending(t, x)
	for _, id := range first {
		if v := f.versions()[id]; v != 7 {
			t.Errorf("request %d has version %d after the start", id, v)
		}
	}
	if told.Load() == 0 {
		t.Error("Indexed was not called")
	}
	later := f.write(2)
	x.Wake()
	waitPending(t, x)
	for _, id := range later {
		if v := f.versions()[id]; v != 7 {
			t.Errorf("request %d has version %d after Wake", id, v)
		}
	}
	list, err := f.st.Requests(t.Context(), store.RequestFilter{Limit: 10, Search: "get /", Finding: "seen"})
	if err != nil || len(list) != 5 {
		t.Errorf("filtered list = %d requests, %v", len(list), err)
	}
}

func TestPendingSkipsWhatWasIndexed(t *testing.T) {
	f := newFixture(t)
	f.write(4)
	x, stop := f.start(1, derive, nil)
	waitPending(t, x)
	stop()
	// A new start finds nothing due and must not count the indexed ones.
	n := len(f.st.writes)
	y, _ := f.start(1, derive, nil)
	waitPending(t, y)
	if len(f.st.writes) != n {
		t.Errorf("indexed again without a new version: %d writes", len(f.st.writes)-n)
	}
}

func TestNewVersionIndexesAgain(t *testing.T) {
	f := newFixture(t)
	ids := f.write(3)
	x, stop := f.start(1, derive, nil)
	waitPending(t, x)
	stop()
	y, _ := f.start(2, derive, nil)
	waitPending(t, y)
	for _, id := range ids {
		if v := f.versions()[id]; v != 2 {
			t.Errorf("request %d has version %d, want 2", id, v)
		}
	}
}

func TestSkipsDeletedRequests(t *testing.T) {
	f := newFixture(t)
	ids := f.write(3)
	f.st.missing[ids[1]] = true
	x, _ := f.start(1, derive, nil)
	waitPending(t, x)
	v := f.versions()
	if v[ids[0]] != 1 || v[ids[2]] != 1 || v[ids[1]] != 0 {
		t.Errorf("versions = %v", v)
	}
}

func TestRetriesAfterFailure(t *testing.T) {
	old := retryAfter
	retryAfter = 10 * time.Millisecond
	t.Cleanup(func() { retryAfter = old })
	f := newFixture(t)
	ids := f.write(2)
	f.st.fail = 2
	x, _ := f.start(1, derive, nil)
	waitPending(t, x)
	for _, id := range ids {
		if v := f.versions()[id]; v != 1 {
			t.Errorf("request %d has version %d after the store recovered", id, v)
		}
	}
}

// Large text splits a batch, so that one transaction never holds the
// write lock for long.
func TestBoundsTransactions(t *testing.T) {
	f := newFixture(t)
	f.write(batchRequests + 5)
	big := func(r store.Request) store.IndexEntry {
		return store.IndexEntry{RequestID: r.ID, BodyText: strings.Repeat("x", batchText/3)}
	}
	x, _ := f.start(1, big, nil)
	waitPending(t, x)
	f.st.mu.Lock()
	defer f.st.mu.Unlock()
	total := 0
	for _, w := range f.st.writes {
		text := 0
		for _, e := range w {
			text += len(e.BodyText)
		}
		if len(w) > batchRequests || text > batchText+batchText/3 {
			t.Errorf("one write held %d entries with %d bytes of text", len(w), text)
		}
		total += len(w)
	}
	if total != batchRequests+5 {
		t.Errorf("indexed %d requests, want %d", total, batchRequests+5)
	}
}

func TestPendingBeforeStart(t *testing.T) {
	f := newFixture(t)
	f.write(3)
	x := New(Options{Store: f.st, Version: 1, Derive: derive, Logger: slog.New(slog.DiscardHandler)})
	if n, err := x.Pending(t.Context()); err != nil || n != 3 {
		t.Errorf("pending before Run = %d, %v", n, err)
	}
	x.Wake()
	x.Wake() // never blocks
}

// A request that makes the analysis panic is recorded as failed; the
// others are indexed and the indexer goes on.
func TestRecordsAFailedAnalysis(t *testing.T) {
	f := newFixture(t)
	ids := f.write(3)
	panicky := func(r store.Request) store.IndexEntry {
		if r.ID == ids[1] {
			panic("parser bug")
		}
		return derive(r)
	}
	x, _ := f.start(1, panicky, nil)
	waitPending(t, x)
	list, err := f.st.Requests(t.Context(), store.RequestFilter{Limit: 10, Finding: "analysis_failed"})
	if err != nil || len(list) != 1 || list[0].ID != ids[1] {
		t.Fatalf("failed = %+v, %v", list, err)
	}
	if v := f.versions(); v[ids[0]] != 1 || v[ids[2]] != 1 {
		t.Errorf("versions = %v", v)
	}
	later := f.write(1)
	x.Wake()
	waitPending(t, x)
	if v := f.versions()[later[0]]; v != 1 {
		t.Errorf("request after the failure has version %d", v)
	}
}

// The store is purged at the start, because the process before may have
// stopped before it was done, and after every deletion, step by step until
// nothing is left.
func TestPurgesAtTheStartAndAfterDeletions(t *testing.T) {
	f := newFixture(t)
	f.st.purge = func(call int) (store.PurgeState, error) {
		if call == 3 || call >= 5 {
			return store.PurgeDone, nil
		}
		return store.PurgeMore, nil
	}
	x, _ := f.start(1, derive, nil)
	f.waitPurges(3)
	// New requests alone do not purge.
	f.write(1)
	x.Wake()
	waitPending(t, x)
	f.st.mu.Lock()
	if f.st.purges != 3 {
		t.Errorf("%d steps, want 3: the store said it was done", f.st.purges)
	}
	f.st.mu.Unlock()
	x.Purge()
	f.waitPurges(5)
}

// New requests are indexed between two steps, not after the last one.
func TestIndexesWhilePurging(t *testing.T) {
	f := newFixture(t)
	var finish atomic.Bool
	f.st.purge = func(int) (store.PurgeState, error) {
		if finish.Load() {
			return store.PurgeDone, nil
		}
		return store.PurgeMore, nil
	}
	x, _ := f.start(1, derive, nil)
	f.waitPurges(2)
	ids := f.write(1)
	x.Wake()
	waitPending(t, x)
	if v := f.versions()[ids[0]]; v != 1 {
		t.Errorf("request has version %d while purging", v)
	}
	finish.Store(true)
}

// A long backlog does not hold up the purge: what an analyst deleted must
// not stay in the files until everything else is analyzed.
func TestPurgesDuringTheBacklog(t *testing.T) {
	f := newFixture(t)
	f.write(3 * batchRequests)
	finish := make(chan struct{})
	held := make(chan struct{}, 1)
	// The analysis stops in its second batch until the test has seen a
	// step of the purge, which must come before that batch.
	var seen atomic.Int32
	slow := func(r store.Request) store.IndexEntry {
		if seen.Add(1) == batchRequests+1 {
			held <- struct{}{}
			<-finish
		}
		return derive(r)
	}
	x, _ := f.start(1, slow, nil)
	<-held
	f.st.mu.Lock()
	if f.st.purges == 0 {
		t.Error("no step of the purge before the second batch")
	}
	f.st.mu.Unlock()
	close(finish)
	waitPending(t, x)
}

// While the analysis keeps failing, the purge goes on.
func TestPurgesWhileTheAnalysisFails(t *testing.T) {
	f := newFixture(t)
	f.write(1)
	f.st.fail = 1 // and the next try is retryAfter away
	f.st.purge = func(call int) (store.PurgeState, error) {
		if call >= 5 {
			return store.PurgeDone, nil
		}
		return store.PurgeMore, nil
	}
	start := time.Now()
	f.start(1, derive, nil)
	f.waitPurges(5)
	if d := time.Since(start); d >= retryAfter {
		t.Errorf("the purge waited %s, as long as the analysis", d)
	}
}

// A reader in the way makes the next step wait a little. A failure makes it
// wait longer each time, but never ends the purge: new requests do not bring
// it forward, and it goes on without another deletion.
func TestPurgeWaitsAndTriesAgain(t *testing.T) {
	oldPurge, oldRetry := purgeRetry, retryAfter
	purgeRetry, retryAfter = 20*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { purgeRetry, retryAfter = oldPurge, oldRetry })
	f := newFixture(t)
	var (
		mu    sync.Mutex
		times []time.Time
	)
	f.st.purge = func(call int) (store.PurgeState, error) {
		mu.Lock()
		defer mu.Unlock()
		times = append(times, time.Now())
		switch call {
		case 1:
			return store.PurgeBlocked, nil
		case 2, 3:
			return store.PurgeMore, errors.New("disk full")
		}
		return store.PurgeDone, nil
	}
	x, _ := f.start(1, derive, nil)
	f.waitPurges(2)
	for range 5 {
		f.write(1)
		x.Wake()
		waitPending(t, x)
	}
	f.waitPurges(4)
	mu.Lock()
	defer mu.Unlock()
	for i, want := range []time.Duration{purgeRetry, retryAfter, 2 * retryAfter} {
		if got := times[i+1].Sub(times[i]); got < want {
			t.Errorf("step %d came after %s, want %s or more", i+2, got, want)
		}
	}
}

// A request deleted between the look at the backlog and the writing of its
// entry is no failure, and nothing stays pending.
func TestDeletedBeforeItsEntryIsWritten(t *testing.T) {
	f := newFixture(t)
	ids := f.write(5)
	gone := func(r store.Request) store.IndexEntry {
		if r.ID == ids[1] {
			if n, err := f.st.DeleteRequests(t.Context(), []int64{ids[1], ids[3]}); err != nil || n != 2 {
				t.Errorf("DeleteRequests = %d, %v", n, err)
			}
		}
		return derive(r)
	}
	x, _ := f.start(1, gone, nil)
	waitPending(t, x)
	v := f.versions()
	if len(v) != 3 || v[ids[0]] != 1 || v[ids[2]] != 1 || v[ids[4]] != 1 {
		t.Errorf("versions = %v", v)
	}
	list, err := f.st.Requests(t.Context(), store.RequestFilter{Limit: 10, Finding: "seen"})
	if err != nil || len(list) != 3 {
		t.Errorf("found %d, %v, want the 3 that are left", len(list), err)
	}
}
