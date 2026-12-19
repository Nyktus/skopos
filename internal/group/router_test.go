// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/sqlite"
)

// fakeLoader returns groups that a test sets directly.
type fakeLoader struct {
	mu     sync.Mutex
	groups []store.Group
	err    error
}

func (f *fakeLoader) Groups(context.Context) ([]store.Group, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.groups, f.err
}

func (f *fakeLoader) set(groups ...store.Group) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups = groups
}

func grp(id int64, prefix, host string, w *store.Window) store.Group {
	s := spec(prefix)
	s.Host = host
	return store.Group{ID: id, GroupSpec: s, Window: w}
}

// limited is a group whose last window ended at its limit.
func limited(id int64, prefix string) store.Group {
	g := grp(id, prefix, "", nil)
	g.LastWindow = &store.Window{StopReason: store.StopLimit}
	return g
}

func win(id int64, limit, captured int) *store.Window {
	return &store.Window{ID: id, Limit: limit, Captured: captured}
}

func newRouter(t *testing.T, l Loader) *Router {
	t.Helper()
	r, err := NewRouter(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRouteOrderAndState(t *testing.T) {
	t.Parallel()
	l := &fakeLoader{}
	l.set(
		grp(1, "/api/v1", "", win(11, 25, 0)),
		grp(2, "/api", "", nil), // stopped
		grp(3, "/", "only.example", win(13, 25, 0)),
		grp(4, "/full", "", win(14, 5, 5)),
		limited(6, "/done"),
		grp(5, "/", "", win(15, 25, 0)),
	)
	r := newRouter(t, l)
	tests := []struct {
		target, host string
		group        int64
		window       int64
		drop         store.DropReason
	}{
		{"/api/v1/x", "h", 1, 11, ""},
		{"/api/v1", "h", 1, 11, ""},
		{"/api/v2", "h", 2, 0, store.DropGroupStopped}, // stopped group takes it, no fall-through
		{"/api", "h", 2, 0, store.DropGroupStopped},
		{"/apix", "h", 5, 15, ""},
		{"/x", "ONLY.example:80", 3, 13, ""},
		{"/api/v1", "only.example", 1, 11, ""}, // order wins over host
		{"/full/a", "h", 4, 0, store.DropLimitReached},
		{"/fullx", "h", 5, 15, ""},
		{"/done/x", "h", 6, 0, store.DropLimitReached}, // window closed by the store at its limit
		{"*", "h", 5, 15, ""},
		{"/%61pi/v1", "h", 1, 11, ""},
		{"/api%2Fv1", "h", 1, 11, ""},
		{"//api/v1", "h", 5, 15, ""},
	}
	for _, tc := range tests {
		d := r.Route([]byte(tc.target), []byte(tc.host), HTTP)
		if d.Group != tc.group || d.Window != tc.window || d.Drop != tc.drop || d.Recorded() != (tc.drop == "") ||
			(d.Responder != nil) != (tc.drop == "") {
			t.Errorf("Route(%q, %q) = group %d window %d drop %q recorded %v; want %d %d %q",
				tc.target, tc.host, d.Group, d.Window, d.Drop, d.Recorded(), tc.group, tc.window, tc.drop)
		}
	}

	l.set(grp(1, "/a", "", win(11, 25, 0)))
	if err := r.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	d := r.Route([]byte("/b"), nil, HTTP)
	if d.Group != 0 || d.Drop != store.DropNoGroup || d.Recorded() || string(d.Path) != "/b" {
		t.Errorf("no group: %+v", d)
	}
}

func TestRouteLimit(t *testing.T) {
	t.Parallel()
	l := &fakeLoader{}
	l.set(grp(1, "/", "", win(11, 3, 1)))
	r := newRouter(t, l)
	// The window had 1 of 3 places used when it was loaded.
	for i := range 2 {
		if d := r.Route([]byte("/"), nil, HTTP); !d.Recorded() {
			t.Fatalf("request %d not recorded: %+v", i, d)
		}
	}
	d := r.Route([]byte("/"), nil, HTTP)
	if d.Recorded() || d.Drop != store.DropLimitReached || d.Group != 1 {
		t.Fatalf("over the limit: %+v", d)
	}

	// A reload keeps the count of a window that stays open, although the
	// store has not seen the reserved places yet.
	if err := r.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/"), nil, HTTP); d.Recorded() {
		t.Fatalf("reload reset the count: %+v", d)
	}

	// A released place can be taken again, once.
	l.set(grp(1, "/", "", win(12, 1, 0)))
	if err := r.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := r.Route([]byte("/"), nil, HTTP)
	if !first.Recorded() || first.Window != 12 {
		t.Fatalf("new window: %+v", first)
	}
	first.Release()
	first.Release()
	if first.Recorded() {
		t.Error("released decision still recorded")
	}
	if d := r.Route([]byte("/"), nil, HTTP); !d.Recorded() {
		t.Fatalf("released place not available: %+v", d)
	}
	if d := r.Route([]byte("/"), nil, HTTP); d.Recorded() {
		t.Fatalf("double release gave two places: %+v", d)
	}
	var none Decision
	none.Release()
}

func TestSlotBounds(t *testing.T) {
	t.Parallel()
	s := &slot{limit: 1}
	// A release without a reservation must not create a place beyond
	// the limit.
	s.release()
	if !s.reserve() || s.reserve() {
		t.Errorf("limit 1 after a stray release: used %d", s.used.Load())
	}
}

func TestRouteLimitConcurrent(t *testing.T) {
	t.Parallel()
	const limit, workers, each = 25, 16, 20
	l := &fakeLoader{}
	l.set(grp(1, "/", "", win(11, limit, 0)))
	r := newRouter(t, l)
	var recorded, dropped atomic.Int64
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := range each {
				// Reloads in between must not lose or duplicate places.
				if w == 0 && i%5 == 0 {
					if err := r.Reload(context.Background()); err != nil {
						t.Error(err)
					}
				}
				d := r.Route([]byte("/x"), nil, HTTP)
				switch {
				case d.Recorded():
					recorded.Add(1)
				case d.Drop == store.DropLimitReached:
					dropped.Add(1)
				default:
					t.Errorf("decision %+v", d)
				}
			}
		})
	}
	wg.Wait()
	if recorded.Load() != limit || dropped.Load() != workers*each-limit {
		t.Errorf("recorded %d, dropped %d; want %d, %d", recorded.Load(), dropped.Load(), limit, workers*each-limit)
	}
}

func TestReloadErrorKeepsSnapshot(t *testing.T) {
	t.Parallel()
	l := &fakeLoader{}
	l.set(grp(1, "/", "", win(11, 25, 0)))
	r := newRouter(t, l)
	l.mu.Lock()
	l.err = errors.New("db down")
	l.mu.Unlock()
	if err := r.Reload(t.Context()); err == nil {
		t.Fatal("Reload without error")
	}
	if d := r.Route([]byte("/"), nil, HTTP); !d.Recorded() {
		t.Errorf("snapshot lost after a failed reload: %+v", d)
	}

	bad := grp(2, "/", "", nil)
	bad.Response.Status = 100
	l.mu.Lock()
	l.err = nil
	l.groups = []store.Group{bad}
	l.mu.Unlock()
	if err := r.Reload(t.Context()); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("Reload with an invalid response: %v", err)
	}
	if _, err := NewRouter(t.Context(), l); err == nil {
		t.Error("NewRouter with an invalid response")
	}
}

func openStore(t *testing.T) store.Store {
	t.Helper()
	st, err := sqlite.Open(t.Context(), sqlite.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	return st
}

// TestServiceKeepsRouterCurrent runs the router on a real store and changes
// groups through the service, as the UI will.
func TestServiceKeepsRouterCurrent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openStore(t)
	r := newRouter(t, st)
	svc := NewService(st, r.Reload)

	in := spec("/hook/")
	in.Host = "API.example:80"
	in.Limit = 2
	hook, err := svc.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if hook.PathPrefix != "/hook" || hook.Host != "api.example" {
		t.Errorf("stored %q %q, want normalized", hook.PathPrefix, hook.Host)
	}
	all, err := svc.Create(ctx, spec("/"))
	if err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/hook/a"), []byte("api.example"), HTTP); d.Group != hook.ID || d.Drop != store.DropGroupStopped {
		t.Fatalf("stopped group: %+v", d)
	}

	if err := svc.StartAll(ctx); err != nil {
		t.Fatal(err)
	}
	var decisions []Decision
	for range 3 {
		decisions = append(decisions, r.Route([]byte("/hook/a"), []byte("api.example"), HTTP))
	}
	if !decisions[0].Recorded() || !decisions[1].Recorded() || decisions[2].Drop != store.DropLimitReached {
		t.Fatalf("limit 2: %+v", decisions)
	}
	if d := r.Route([]byte("/other"), []byte("api.example"), HTTP); d.Group != all.ID || !d.Recorded() {
		t.Fatalf("catch-all: %+v", d)
	}

	// The store counts the two requests again and closes the window.
	batch := store.Batch{}
	for _, d := range decisions[:2] {
		batch.Requests = append(batch.Requests, store.Request{
			RequestSummary: store.RequestSummary{
				GroupID: d.Group, WindowID: d.Window, ReceivedAt: hook.CreatedAt, PeerAddr: "192.0.2.1:1",
				Target: []byte("/hook/a"), Path: d.Path, BodySizeExact: true, ResponseStatus: d.Responder.Status(),
			},
		})
	}
	ids, err := st.WriteBatch(ctx, batch)
	if err != nil || ids[0] == 0 || ids[1] == 0 {
		t.Fatalf("WriteBatch = %v, %v", ids, err)
	}
	w, err := st.Window(ctx, decisions[0].Window)
	if err != nil || w.Open() || w.StopReason != store.StopLimit {
		t.Fatalf("window after the limit = %+v, %v", w, err)
	}
	got, err := st.Request(ctx, ids[0])
	if err != nil || string(got.Path) != "/hook/a" {
		t.Fatalf("stored path = %q, %v", got.Path, err)
	}
	// After the store closed the window, a reload must not turn the full
	// group into a stopped one.
	if err := r.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/hook/a"), []byte("api.example"), HTTP); d.Drop != store.DropLimitReached {
		t.Fatalf("full group after reload: %+v", d)
	}

	// Start opens a new window with the full limit.
	if _, err := svc.Start(ctx, hook.ID); err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/hook"), []byte("api.example"), HTTP); !d.Recorded() || d.Window == decisions[0].Window {
		t.Fatalf("after restart: %+v", d)
	}

	if err := svc.Stop(ctx, hook.ID); err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/hook"), []byte("api.example"), HTTP); d.Drop != store.DropGroupStopped {
		t.Fatalf("after stop: %+v", d)
	}
	if err := svc.Reorder(ctx, []int64{all.ID, hook.ID}); err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/hook"), []byte("api.example"), HTTP); d.Group != all.ID {
		t.Fatalf("after reorder: %+v", d)
	}
	upd := spec("/x")
	if _, err := svc.Update(ctx, all.ID, upd); err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/hook"), []byte("api.example"), HTTP); d.Group != hook.ID {
		t.Fatalf("after update: %+v", d)
	}
	if _, err := svc.Delete(ctx, hook.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	if d := r.Route([]byte("/x"), nil, HTTP); d.Drop != store.DropGroupStopped {
		t.Fatalf("after stop all: %+v", d)
	}
	if d := r.Route([]byte("/hook"), []byte("api.example"), HTTP); d.Drop != store.DropNoGroup {
		t.Fatalf("after delete: %+v", d)
	}
}

// cancelAfter cancels the caller's context right after the store accepted a
// stop, like a client that goes away.
type cancelAfter struct {
	store.Store
	cancel context.CancelFunc
}

func (c cancelAfter) StopGroup(ctx context.Context, id int64) error {
	err := c.Store.StopGroup(ctx, id)
	c.cancel()
	return err
}

func TestServiceReloadsAfterTheCallerLeft(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	r := newRouter(t, st)
	setup := NewService(st, r.Reload)
	g, err := setup.Create(t.Context(), spec("/"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Start(t.Context(), g.ID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc := NewService(cancelAfter{Store: st, cancel: cancel}, r.Reload)
	if err := svc.Stop(ctx, g.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if d := r.Route([]byte("/"), nil, HTTP); d.Drop != store.DropGroupStopped {
		t.Fatalf("capture still records after the stop: %+v", d)
	}
}

func TestServiceErrors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openStore(t)
	var calls atomic.Int64
	fail := errors.New("reload failed")
	svc := NewService(st, func(context.Context) error {
		calls.Add(1)
		return fail
	})

	// Invalid settings never reach the store and change nothing.
	if _, err := svc.Create(ctx, spec("/a/../b")); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("Create invalid: %v", err)
	}
	if _, err := svc.Update(ctx, 1, spec("nope")); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("Update invalid: %v", err)
	}
	// A change the store refuses does not reload.
	if _, err := svc.Delete(ctx, 99); !errors.Is(err, store.ErrNotFound) || errors.Is(err, ErrCaptureStale) {
		t.Errorf("Delete unknown: %v", err)
	}
	if calls.Load() != 0 {
		t.Errorf("%d reloads without a change", calls.Load())
	}
	// A change that the store accepted stays, and the error says that
	// capture does not know of it.
	g, err := svc.Create(ctx, spec("/a"))
	if !errors.Is(err, fail) || !errors.Is(err, ErrCaptureStale) || g.ID == 0 {
		t.Errorf("Create with failing reload = %+v, %v", g, err)
	}
	if gs, _ := st.Groups(ctx); len(gs) != 1 {
		t.Errorf("groups = %+v", gs)
	}
	if NewService(st, nil).StartAll(ctx) != nil {
		t.Error("service without capture failed")
	}
}

// partStore fails every deletion after some requests are gone, and reports
// whether the context it was called with had ended.
type partStore struct {
	store.Store
	removed int64
	ended   bool
}

func (s *partStore) fail(ctx context.Context) (int64, error) {
	s.ended = ctx.Err() != nil
	return s.removed, errors.New("disk full")
}

func (s *partStore) DeleteGroup(ctx context.Context, _ int64) (int64, error) { return s.fail(ctx) }

func (s *partStore) EmptyGroup(ctx context.Context, _ int64) (int64, error) { return s.fail(ctx) }

func (s *partStore) DeleteRequests(ctx context.Context, _ []int64) (int64, error) { return s.fail(ctx) }

// TestPartialDeletionIsTold: a deletion that failed on the way has removed
// requests, so capture and the views are told; and it does not stop because
// the client went away.
func TestPartialDeletionIsTold(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, removed := range []int64{0, 3} {
		st := &partStore{removed: removed}
		calls := int64(0)
		svc := NewService(st, func(context.Context) error { calls++; return nil })
		for what, del := range map[string]func() (int64, error){
			"Delete":         func() (int64, error) { return svc.Delete(ctx, 1) },
			"Empty":          func() (int64, error) { return svc.Empty(ctx, 1) },
			"DeleteRequests": func() (int64, error) { return svc.DeleteRequests(ctx, []int64{1}) },
		} {
			calls = 0
			n, err := del()
			if n != removed || err == nil || errors.Is(err, ErrCaptureStale) {
				t.Errorf("%s = %d, %v", what, n, err)
			}
			if want := min(removed, 1); calls != want {
				t.Errorf("%s with %d removed told capture %d times, want %d", what, removed, calls, want)
			}
			if st.ended {
				t.Errorf("%s ended with the context of the client", what)
			}
		}
	}
}
