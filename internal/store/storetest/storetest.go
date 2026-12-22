// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package storetest holds the conformance tests that every implementation
// of store.Store must pass. An implementation calls Run from its own tests
// with a factory that opens an empty store.
package storetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/store"
)

// Factory opens an empty store whose clock is now. The store is closed by
// the test.
type Factory func(t *testing.T, now func() time.Time) store.Store

// Clock is a manual clock for tests. It starts at a fixed time with whole
// microseconds, the precision of the stores.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock returns a clock at a fixed time.
func NewClock() *Clock {
	return &Clock{t: time.Date(2026, 12, 11, 10, 0, 0, 123456000, time.UTC)}
}

// Now returns the time of the clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
}

type env struct {
	t     *testing.T
	s     store.Store
	clock *Clock
}

func open(t *testing.T, f Factory) *env {
	t.Helper()
	c := NewClock()
	s := f(t, c.Now)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return &env{t: t, s: s, clock: c}
}

func (e *env) ctx() context.Context { return e.t.Context() }

// Spec returns a valid group spec for a prefix.
func Spec(prefix string) store.GroupSpec {
	return store.GroupSpec{
		PathPrefix: prefix,
		Limit:      25,
		Response:   store.Response{Responder: store.ResponderStatic, Status: 200},
	}
}

func (e *env) create(prefix string) store.Group {
	e.t.Helper()
	g, err := e.s.CreateGroup(e.ctx(), Spec(prefix))
	if err != nil {
		e.t.Fatalf("CreateGroup(%q): %v", prefix, err)
	}
	return g
}

func (e *env) createLimit(prefix string, limit int) store.Group {
	e.t.Helper()
	spec := Spec(prefix)
	spec.Limit = limit
	g, err := e.s.CreateGroup(e.ctx(), spec)
	if err != nil {
		e.t.Fatalf("CreateGroup(%q): %v", prefix, err)
	}
	return g
}

func (e *env) start(id int64) store.Window {
	e.t.Helper()
	w, err := e.s.StartGroup(e.ctx(), id)
	if err != nil {
		e.t.Fatalf("StartGroup(%d): %v", id, err)
	}
	return w
}

func (e *env) groups() []store.Group {
	e.t.Helper()
	gs, err := e.s.Groups(e.ctx())
	if err != nil {
		e.t.Fatalf("Groups: %v", err)
	}
	return gs
}

func (e *env) prefixes() []string {
	e.t.Helper()
	var ps []string
	for i, g := range e.groups() {
		if g.Position != i {
			e.t.Errorf("group %q at index %d has position %d", g.PathPrefix, i, g.Position)
		}
		ps = append(ps, g.PathPrefix)
	}
	return ps
}

func (e *env) window(id int64) store.Window {
	e.t.Helper()
	w, err := e.s.Window(e.ctx(), id)
	if err != nil {
		e.t.Fatalf("Window(%d): %v", id, err)
	}
	return w
}

func (e *env) write(b store.Batch) []int64 {
	e.t.Helper()
	ids, err := e.s.WriteBatch(e.ctx(), b)
	if err != nil {
		e.t.Fatalf("WriteBatch: %v", err)
	}
	return ids
}

// Req returns a request for a window with distinct raw bytes.
func Req(w store.Window, at time.Time, n int) store.Request {
	head := fmt.Appendf(nil, "GET /r%d HTTP/1.1\r\nHost: example\r\n\r\n", n)
	return store.Request{
		RequestSummary: store.RequestSummary{
			GroupID: w.GroupID, WindowID: w.ID, ReceivedAt: at, PeerAddr: "192.0.2.1:4711",
			Proto: []byte("HTTP/1.1"), Method: []byte("GET"), Target: fmt.Appendf(nil, "/r%d", n),
			Path: fmt.Appendf(nil, "/r%d", n), Host: []byte("example"), HeadSize: int64(len(head)), ResponseStatus: 200, BodySizeExact: true,
		},
		Head:     head,
		Body:     []byte{},
		Trailing: []byte{},
	}
}

func wantErr(t *testing.T, err, want error, what string) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: error %v, want %v", what, err, want)
	}
}

// Run runs every conformance test against stores from f.
func Run(t *testing.T, f Factory) {
	t.Helper()
	tests := []struct {
		name string
		fn   func(*env)
	}{
		{"CreateGroupOrder", testCreateGroupOrder},
		{"GroupRoundTrip", testGroupRoundTrip},
		{"GroupConflictAndInvalid", testGroupConflictAndInvalid},
		{"MaxGroups", testMaxGroups},
		{"UpdateGroup", testUpdateGroup},
		{"DeleteGroup", testDeleteGroup},
		{"ReorderGroups", testReorderGroups},
		{"StartStop", testStartStop},
		{"StartStopAll", testStartStopAll},
		{"NotFound", testNotFound},
		{"WriteAndReadRequest", testWriteAndReadRequest},
		{"Limit", testLimit},
		{"StoppedWindowStillStores", testStoppedWindowStillStores},
		{"DeletedGroupDiscarded", testDeletedGroupDiscarded},
		{"IDsNotReused", testIDsNotReused},
		{"Drops", testDrops},
		{"StoredBytes", testStoredBytes},
		{"TrailingBounds", testTrailingBounds},
		{"TLS", testTLS},
		{"TLSBounds", testTLSBounds},
		{"JA4", testJA4},
		{"JA4Bounds", testJA4Bounds},
		{"Proxy", testProxy},
		{"ProxyBounds", testProxyBounds},
		{"Settings", testSettings},
		{"BatchIsAtomic", testBatchIsAtomic},
		{"ListRequests", testListRequests},
		{"ListBoundsValues", testListBoundsValues},
		{"ConcurrentBatches", testConcurrentBatches},
		{"IndexBacklog", testIndexBacklog},
		{"WriteIndex", testWriteIndex},
		{"Search", testSearch},
		{"ListFilters", testListFilters},
		{"CodeSets", testCodeSets},
		{"IndexFollowsDelete", testIndexFollowsDelete},
		{"DeleteRequests", testDeleteRequests},
		{"DeleteRequestsBounds", testDeleteRequestsBounds},
		{"EmptyGroup", testEmptyGroup},
		{"Purge", testPurge},
		{"ConcurrentDeletes", testConcurrentDeletes},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.fn(open(t, f)) })
	}
}

func testCreateGroupOrder(e *env) {
	t := e.t
	e.create("/a")
	e.create("/")
	e.create("/b")
	e.create("/c")
	// New groups go above the catch-all group.
	if got, want := e.prefixes(), []string{"/a", "/b", "/c", "/"}; !slices.Equal(got, want) {
		t.Fatalf("order = %q, want %q", got, want)
	}
}

func testGroupRoundTrip(e *env) {
	t := e.t
	spec := store.GroupSpec{
		PathPrefix: "/hook",
		Host:       "api.example",
		Limit:      7,
		Response: store.Response{
			Responder: store.ResponderStatic,
			Status:    202,
			Headers: []store.Header{
				{Name: "X-A", Value: "1"}, {Name: "Set-Cookie", Value: "a=1"}, {Name: "Set-Cookie", Value: "b=2"},
			},
			Body: []byte("{\"ok\":true}\x00\xff"),
		},
	}
	g, err := e.s.CreateGroup(e.ctx(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if g.ID == 0 || g.Running() || !g.CreatedAt.Equal(e.clock.Now()) {
		t.Errorf("created group = %+v", g)
	}
	got := e.groups()
	if len(got) != 1 {
		t.Fatalf("Groups = %+v", got)
	}
	if !specEqual(got[0].GroupSpec, spec) {
		t.Errorf("stored spec = %+v, want %+v", got[0].GroupSpec, spec)
	}
}

func specEqual(a, b store.GroupSpec) bool {
	return a.PathPrefix == b.PathPrefix && a.Host == b.Host && a.Limit == b.Limit &&
		a.Response.Responder == b.Response.Responder && a.Response.Status == b.Response.Status &&
		slices.Equal(a.Response.Headers, b.Response.Headers) && bytes.Equal(a.Response.Body, b.Response.Body)
}

func testGroupConflictAndInvalid(e *env) {
	t := e.t
	e.create("/a")
	_, err := e.s.CreateGroup(e.ctx(), Spec("/a"))
	wantErr(t, err, store.ErrConflict, "same prefix and host")

	other := Spec("/a")
	other.Host = "example"
	if _, err := e.s.CreateGroup(e.ctx(), other); err != nil {
		t.Errorf("same prefix, other host: %v", err)
	}

	for name, mutate := range map[string]func(*store.GroupSpec){
		"empty prefix":  func(s *store.GroupSpec) { s.PathPrefix = "" },
		"limit 0":       func(s *store.GroupSpec) { s.Limit = 0 },
		"limit too big": func(s *store.GroupSpec) { s.Limit = store.MaxLimit + 1 },
		"status 199":    func(s *store.GroupSpec) { s.Response.Status = 199 },
		"status 600":    func(s *store.GroupSpec) { s.Response.Status = 600 },
		"responder":     func(s *store.GroupSpec) { s.Response.Responder = "openapi" },
		"body too big":  func(s *store.GroupSpec) { s.Response.Body = make([]byte, store.MaxResponseBodyBytes+1) },
		// Text that a store cannot keep faithfully, or a second spelling
		// of a host that would get past the uniqueness of host and prefix.
		"prefix not UTF-8":   func(s *store.GroupSpec) { s.PathPrefix = "/\xff" },
		"prefix with NUL":    func(s *store.GroupSpec) { s.PathPrefix = "/a\x00" },
		"host in upper case": func(s *store.GroupSpec) { s.Host = "Example" },
		"host not UTF-8":     func(s *store.GroupSpec) { s.Host = "\xfe" },
		"host with NUL":      func(s *store.GroupSpec) { s.Host = "a\x00" },
		"header name not UTF-8": func(s *store.GroupSpec) {
			s.Response.Headers = []store.Header{{Name: "X-\xff", Value: "1"}}
		},
		"header value with NUL": func(s *store.GroupSpec) {
			s.Response.Headers = []store.Header{{Name: "X-A", Value: "a\x00b"}}
		},
	} {
		spec := Spec("/x")
		mutate(&spec)
		_, err := e.s.CreateGroup(e.ctx(), spec)
		wantErr(t, err, store.ErrInvalid, name)
	}
	if n := len(e.groups()); n != 2 {
		t.Errorf("%d groups after rejected creates, want 2", n)
	}
}

func testMaxGroups(e *env) {
	t := e.t
	for i := range store.MaxGroups {
		e.create(fmt.Sprintf("/g%d", i))
	}
	_, err := e.s.CreateGroup(e.ctx(), Spec("/one-more"))
	wantErr(t, err, store.ErrConflict, "group beyond the maximum")
	if n := len(e.groups()); n != store.MaxGroups {
		t.Errorf("%d groups, want %d", n, store.MaxGroups)
	}
	// Room again after a delete.
	if _, err := e.s.DeleteGroup(e.ctx(), e.groups()[0].ID); err != nil {
		t.Fatal(err)
	}
	e.create("/one-more")
}

func testUpdateGroup(e *env) {
	t := e.t
	a := e.create("/a")
	e.create("/b")
	w := e.start(a.ID)

	spec := Spec("/a2")
	spec.Limit = 3
	spec.Response.Status = 418
	g, err := e.s.UpdateGroup(e.ctx(), a.ID, spec)
	if err != nil {
		t.Fatal(err)
	}
	if !specEqual(g.GroupSpec, spec) || g.Position != 0 {
		t.Errorf("updated = %+v", g)
	}
	// The open window keeps the limit it started with.
	if g.Window == nil || g.Window.ID != w.ID || g.Window.Limit != 25 {
		t.Errorf("window after update = %+v", g.Window)
	}

	_, err = e.s.UpdateGroup(e.ctx(), a.ID, Spec("/b"))
	wantErr(t, err, store.ErrConflict, "update to an existing prefix")
	bad := Spec("/a")
	bad.Limit = 0
	_, err = e.s.UpdateGroup(e.ctx(), a.ID, bad)
	wantErr(t, err, store.ErrInvalid, "update to an invalid limit")
}

func testDeleteGroup(e *env) {
	t := e.t
	a := e.create("/a")
	b := e.create("/b")
	e.create("/c")
	if counts := e.requestCounts(); len(counts) != 0 {
		t.Errorf("request counts without requests = %v", counts)
	}
	wa := e.start(a.ID)
	w := e.start(b.ID)
	ids := e.write(store.Batch{
		Requests: []store.Request{Req(w, e.clock.Now(), 1), Req(wa, e.clock.Now(), 2), Req(w, e.clock.Now(), 3)},
		Drops:    []store.Drop{{Reason: store.DropGroupStopped, GroupID: b.ID, Count: 2, At: e.clock.Now()}},
	})
	if got, want := e.requestCounts(), map[int64]int64{a.ID: 1, b.ID: 2}; !maps.Equal(got, want) {
		t.Errorf("request counts = %v, want %v", got, want)
	}

	removed, err := e.s.DeleteGroup(e.ctx(), b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Errorf("DeleteGroup removed %d requests, want 2", removed)
	}
	if got, want := e.requestCounts(), map[int64]int64{a.ID: 1}; !maps.Equal(got, want) {
		t.Errorf("request counts after delete = %v, want %v", got, want)
	}
	if got, want := e.prefixes(), []string{"/a", "/c"}; !slices.Equal(got, want) {
		t.Errorf("order after delete = %q, want %q", got, want)
	}
	// Windows, requests and counts go with the group.
	_, err = e.s.Request(e.ctx(), ids[0])
	wantErr(t, err, store.ErrNotFound, "request of a deleted group")
	_, err = e.s.Window(e.ctx(), w.ID)
	wantErr(t, err, store.ErrNotFound, "window of a deleted group")
	if drops, err := e.s.Drops(e.ctx()); err != nil || len(drops) != 0 {
		t.Errorf("Drops = %+v, %v", drops, err)
	}
	if _, err := e.s.Request(e.ctx(), ids[1]); err != nil {
		t.Errorf("request of another group: %v", err)
	}
	_, err = e.s.DeleteGroup(e.ctx(), b.ID)
	wantErr(t, err, store.ErrNotFound, "delete twice")
	// The freed prefix can be used again.
	e.create("/b")
}

func (e *env) requestCounts() map[int64]int64 {
	e.t.Helper()
	counts, err := e.s.GroupRequestCounts(e.ctx())
	if err != nil || counts == nil {
		e.t.Fatalf("GroupRequestCounts = %v, %v", counts, err)
	}
	return counts
}

func testReorderGroups(e *env) {
	t := e.t
	a, b, c := e.create("/a"), e.create("/b"), e.create("/c")
	if err := e.s.ReorderGroups(e.ctx(), []int64{c.ID, a.ID, b.ID}); err != nil {
		t.Fatal(err)
	}
	if got, want := e.prefixes(), []string{"/c", "/a", "/b"}; !slices.Equal(got, want) {
		t.Fatalf("order = %q, want %q", got, want)
	}
	for name, ids := range map[string][]int64{
		"missing":   {c.ID, a.ID},
		"duplicate": {c.ID, a.ID, a.ID},
		"unknown":   {c.ID, a.ID, b.ID, b.ID + 100},
		"replaced":  {c.ID, a.ID, b.ID + 100},
		"empty":     nil,
	} {
		wantErr(t, e.s.ReorderGroups(e.ctx(), ids), store.ErrConflict, name)
	}
	if got, want := e.prefixes(), []string{"/c", "/a", "/b"}; !slices.Equal(got, want) {
		t.Errorf("order after rejected reorders = %q, want %q", got, want)
	}
}

func testStartStop(e *env) {
	t := e.t
	g := e.createLimit("/a", 5)
	if got := e.groups()[0].LastStop(); got != "" {
		t.Errorf("LastStop of a new group = %q", got)
	}
	w := e.start(g.ID)
	if !w.Open() || w.GroupID != g.ID || w.Limit != 5 || w.Captured != 0 || !w.StartedAt.Equal(e.clock.Now()) {
		t.Fatalf("window = %+v", w)
	}
	// Starting a running group keeps its window.
	e.clock.Advance(time.Second)
	if again := e.start(g.ID); again.ID != w.ID || !again.StartedAt.Equal(w.StartedAt) {
		t.Errorf("second start = %+v, want window %d", again, w.ID)
	}
	if gs := e.groups(); gs[0].Window == nil || gs[0].Window.ID != w.ID {
		t.Errorf("group window = %+v", gs[0].Window)
	}

	stopAt := e.clock.Advance(time.Second)
	if err := e.s.StopGroup(e.ctx(), g.ID); err != nil {
		t.Fatal(err)
	}
	got := e.window(w.ID)
	if got.Open() || got.StopReason != store.StopManual || !got.StoppedAt.Equal(stopAt) {
		t.Errorf("stopped window = %+v", got)
	}
	if gs := e.groups(); gs[0].Running() || gs[0].LastStop() != store.StopManual {
		t.Errorf("stopped group: running %v, LastStop %q", gs[0].Running(), gs[0].LastStop())
	}
	// The stopped group keeps its last window, so that it still shows
	// what it captured.
	if lw := e.groups()[0].LastWindow; lw == nil || lw.ID != w.ID || lw.Limit != 5 || !lw.StoppedAt.Equal(stopAt) || lw.StopReason != store.StopManual {
		t.Errorf("last window of a stopped group = %+v", lw)
	}
	if err := e.s.StopGroup(e.ctx(), g.ID); err != nil {
		t.Errorf("stopping a stopped group: %v", err)
	}
	if e.window(w.ID).StoppedAt != stopAt {
		t.Error("second stop changed the window")
	}

	// A new start opens a new window with the full limit.
	next := e.start(g.ID)
	if next.ID == w.ID || next.Captured != 0 || !next.Open() {
		t.Errorf("restart = %+v", next)
	}
	if got := e.groups()[0].LastStop(); got != "" {
		t.Errorf("LastStop of a running group = %q", got)
	}
	if lw := e.groups()[0].LastWindow; lw != nil {
		t.Errorf("last window of a running group = %+v", lw)
	}
}

func testStartStopAll(e *env) {
	t := e.t
	a := e.create("/a")
	e.create("/b")
	e.create("/c")
	wa := e.start(a.ID)
	if err := e.s.StartAll(e.ctx()); err != nil {
		t.Fatal(err)
	}
	for _, g := range e.groups() {
		if !g.Running() {
			t.Errorf("group %q not running", g.PathPrefix)
		}
	}
	if e.groups()[0].Window.ID != wa.ID {
		t.Error("start all replaced the window of a running group")
	}
	if err := e.s.StopAll(e.ctx()); err != nil {
		t.Fatal(err)
	}
	for _, g := range e.groups() {
		if g.Running() {
			t.Errorf("group %q still running", g.PathPrefix)
		}
	}
	if w := e.window(wa.ID); w.StopReason != store.StopManual {
		t.Errorf("window after stop all = %+v", w)
	}
}

func testNotFound(e *env) {
	t := e.t
	if gs := e.groups(); gs == nil || len(gs) != 0 {
		t.Errorf("Groups of an empty store = %#v, want an empty list", gs)
	}
	if drops, err := e.s.Drops(e.ctx()); err != nil || drops == nil || len(drops) != 0 {
		t.Errorf("Drops of an empty store = %#v, %v, want an empty list", drops, err)
	}
	const missing = 4242
	_, err := e.s.UpdateGroup(e.ctx(), missing, Spec("/a"))
	wantErr(t, err, store.ErrNotFound, "UpdateGroup")
	_, err = e.s.DeleteGroup(e.ctx(), missing)
	wantErr(t, err, store.ErrNotFound, "DeleteGroup")
	_, err = e.s.StartGroup(e.ctx(), missing)
	wantErr(t, err, store.ErrNotFound, "StartGroup")
	wantErr(t, e.s.StopGroup(e.ctx(), missing), store.ErrNotFound, "StopGroup")
	_, err = e.s.Request(e.ctx(), missing)
	wantErr(t, err, store.ErrNotFound, "Request")
	_, err = e.s.Window(e.ctx(), missing)
	wantErr(t, err, store.ErrNotFound, "Window")
}

func testWriteAndReadRequest(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)

	full := store.Request{
		RequestSummary: store.RequestSummary{
			GroupID: g.ID, WindowID: w.ID, ReceivedAt: e.clock.Now(), PeerAddr: "[2001:db8::1]:443",
			// Hostile bytes stay bytes: NUL, invalid UTF-8, control characters.
			Proto: []byte("HTTP/1.1"), Method: []byte("G\x00T"), Target: []byte("/a%00?\xff\xfe=\x1b[31m"),
			Path: []byte("/a\x00"), Host: []byte{},
			HeadSize: 9000, BodySize: 5000, BodySizeExact: false, TrailingSize: 70000,
			ParseError: "bad_header", ResponseStatus: 0,
		},
		Head:     []byte("G\x00T /a%00?\xff\xfe=\x1b[31m HTTP/1.1\r\nHost:\r\n\r\n"),
		Body:     []byte("\x00\x01\x02body\xff"),
		Trailing: []byte("GET /smuggled HTTP/1.1\r\n\x00\xff"),
	}
	// Trailing bytes without a body still need their row.
	onlyTrailing := Req(w, e.clock.Now(), 3)
	onlyTrailing.Trailing, onlyTrailing.TrailingSize = []byte("x"), 1
	unreadable := Req(w, e.clock.Now(), 2)
	unreadable.Proto, unreadable.Method, unreadable.Target, unreadable.Path, unreadable.Host = nil, nil, nil, nil, nil

	ids := e.write(store.Batch{Requests: []store.Request{full, unreadable, onlyTrailing}})
	if len(ids) != 3 || ids[0] == 0 || ids[1] <= ids[0] || ids[2] <= ids[1] {
		t.Fatalf("ids = %v", ids)
	}

	got, err := e.s.Request(e.ctx(), ids[0])
	if err != nil {
		t.Fatal(err)
	}
	full.ID = ids[0]
	full.BodyStored = int64(len(full.Body))
	requestEqual(t, got, full)

	got, err = e.s.Request(e.ctx(), ids[1])
	if err != nil {
		t.Fatal(err)
	}
	// Values that could not be read stay distinct from empty values.
	if got.Proto != nil || got.Method != nil || got.Target != nil || got.Path != nil || got.Host != nil {
		t.Errorf("unreadable values = %q %q %q %q %q, want nil", got.Proto, got.Method, got.Target, got.Path, got.Host)
	}
	if got.Body == nil || len(got.Body) != 0 || got.BodyStored != 0 {
		t.Errorf("empty body = %q, stored %d", got.Body, got.BodyStored)
	}
	if got.Trailing == nil || len(got.Trailing) != 0 || got.TrailingSize != 0 {
		t.Errorf("no trailing bytes = %q, size %d", got.Trailing, got.TrailingSize)
	}

	got, err = e.s.Request(e.ctx(), ids[2])
	if err != nil {
		t.Fatal(err)
	}
	onlyTrailing.ID = ids[2]
	requestEqual(t, got, onlyTrailing)

	if w := e.window(w.ID); w.Captured != 3 || !w.Open() {
		t.Errorf("window after two requests = %+v", w)
	}
}

func requestEqual(t *testing.T, got, want store.Request) {
	t.Helper()
	g, w := got.RequestSummary, want.RequestSummary
	if g.ID != w.ID || g.GroupID != w.GroupID || g.WindowID != w.WindowID || !g.ReceivedAt.Equal(w.ReceivedAt) ||
		g.PeerAddr != w.PeerAddr || g.HeadSize != w.HeadSize || g.BodySize != w.BodySize ||
		g.BodySizeExact != w.BodySizeExact || g.BodyStored != w.BodyStored || g.TrailingSize != w.TrailingSize ||
		g.ParseError != w.ParseError || g.ResponseStatus != w.ResponseStatus {
		t.Errorf("summary = %+v\nwant      %+v", g, w)
	}
	tlsEqual(t, g.TLS, w.TLS)
	if g.ClientAddr != w.ClientAddr || (g.Proxy == nil) != (w.Proxy == nil) || g.Proxy != nil && *g.Proxy != *w.Proxy {
		t.Errorf("client %q, proxy %+v; want %q, %+v", g.ClientAddr, g.Proxy, w.ClientAddr, w.Proxy)
	}
	if !alpnEqual(got.ALPN, want.ALPN) {
		t.Errorf("alpn = %q, want %q", got.ALPN, want.ALPN)
	}
	helloEqual(t, got.Hello, want.Hello)
	for name, pair := range map[string][2][]byte{
		"proto": {g.Proto, w.Proto}, "method": {g.Method, w.Method}, "target": {g.Target, w.Target}, "path": {g.Path, w.Path},
		"host": {g.Host, w.Host}, "head": {got.Head, want.Head}, "body": {got.Body, want.Body},
		"trailing": {got.Trailing, want.Trailing},
	} {
		if !bytes.Equal(pair[0], pair[1]) || (pair[0] == nil) != (pair[1] == nil) {
			t.Errorf("%s = %q, want %q", name, pair[0], pair[1])
		}
	}
}

func testLimit(e *env) {
	t := e.t
	g := e.createLimit("/a", 3)
	w := e.start(g.ID)
	t0 := e.clock.Now()
	var reqs []store.Request
	for i := range 3 {
		reqs = append(reqs, Req(w, t0.Add(time.Duration(i)*time.Second), i))
	}
	e.write(store.Batch{Requests: reqs[:2]})
	if got := e.window(w.ID); got.Captured != 2 || !got.Open() {
		t.Fatalf("window = %+v", got)
	}
	e.write(store.Batch{Requests: reqs[2:]})
	got := e.window(w.ID)
	// The request that fills the window stops it, at its time of arrival.
	if got.Captured != 3 || got.StopReason != store.StopLimit || !got.StoppedAt.Equal(reqs[2].ReceivedAt) {
		t.Fatalf("full window = %+v", got)
	}
	if gs := e.groups(); gs[0].Running() || gs[0].LastStop() != store.StopLimit {
		t.Errorf("group after its limit: running %v, LastStop %q", gs[0].Running(), gs[0].LastStop())
	}
	if lw := e.groups()[0].LastWindow; lw == nil || lw.Captured != 3 || lw.Limit != 3 {
		t.Errorf("last window of a group at its limit = %+v", lw)
	}
	// The newest window counts, not the first one.
	e.start(g.ID)
	if err := e.s.StopGroup(e.ctx(), g.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.groups()[0].LastStop(); got != store.StopManual {
		t.Errorf("LastStop after a manual stop that followed the limit = %q", got)
	}

	// A request beyond the limit is counted, not stored.
	extra := Req(w, t0.Add(time.Minute), 9)
	ids := e.write(store.Batch{Requests: []store.Request{extra}})
	if ids[0] != 0 {
		t.Errorf("request beyond the limit got id %d", ids[0])
	}
	if got := e.window(w.ID); got.Captured != 3 {
		t.Errorf("captured = %d, want 3", got.Captured)
	}
	drops, err := e.s.Drops(e.ctx())
	if err != nil {
		t.Fatal(err)
	}
	if len(drops) != 1 || drops[0].Reason != store.DropLimitReached || drops[0].GroupID != g.ID || drops[0].Count != 1 {
		t.Errorf("Drops = %+v", drops)
	}
	if list := e.list(store.RequestFilter{Limit: 10}); len(list) != 3 {
		t.Errorf("%d requests stored, want 3", len(list))
	}
}

func testStoppedWindowStillStores(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	// A request that arrived before the stop is answered and must be
	// stored, even if the batch is written after the stop.
	r := Req(w, e.clock.Now(), 1)
	e.clock.Advance(time.Second)
	if err := e.s.StopGroup(e.ctx(), g.ID); err != nil {
		t.Fatal(err)
	}
	if ids := e.write(store.Batch{Requests: []store.Request{r}}); ids[0] == 0 {
		t.Error("request of a stopped window was discarded")
	}
	if got := e.window(w.ID); got.Captured != 1 || got.StopReason != store.StopManual {
		t.Errorf("window = %+v", got)
	}
}

func testDeletedGroupDiscarded(e *env) {
	t := e.t
	a, b := e.create("/a"), e.create("/b")
	wa, wb := e.start(a.ID), e.start(b.ID)
	ra, rb := Req(wa, e.clock.Now(), 1), Req(wb, e.clock.Now(), 2)
	if _, err := e.s.DeleteGroup(e.ctx(), a.ID); err != nil {
		t.Fatal(err)
	}
	ids := e.write(store.Batch{
		Requests: []store.Request{ra, rb},
		Drops: []store.Drop{
			{Reason: store.DropGroupStopped, GroupID: a.ID, Count: 1, At: e.clock.Now()},
			{Reason: store.DropGroupStopped, GroupID: b.ID, Count: 1, At: e.clock.Now()},
		},
	})
	if ids[0] != 0 || ids[1] == 0 {
		t.Errorf("ids = %v, want the first discarded", ids)
	}
	drops, err := e.s.Drops(e.ctx())
	if err != nil {
		t.Fatal(err)
	}
	if len(drops) != 1 || drops[0].GroupID != b.ID {
		t.Errorf("Drops = %+v, want only group %d", drops, b.ID)
	}

	// A request whose window belongs to another group is refused as well.
	mixed := Req(wb, e.clock.Now(), 3)
	mixed.GroupID = a.ID
	if ids := e.write(store.Batch{Requests: []store.Request{mixed}}); ids[0] != 0 {
		t.Error("request with a window of another group was stored")
	}
}

func testIDsNotReused(e *env) {
	t := e.t
	a := e.create("/a")
	ids := e.write(store.Batch{Requests: []store.Request{Req(e.start(a.ID), e.clock.Now(), 1)}})
	if _, err := e.s.DeleteGroup(e.ctx(), a.ID); err != nil {
		t.Fatal(err)
	}
	b := e.create("/b")
	next := e.write(store.Batch{Requests: []store.Request{Req(e.start(b.ID), e.clock.Now(), 2)}})
	if next[0] <= ids[0] {
		t.Errorf("new request got id %d after deleted id %d", next[0], ids[0])
	}
}

func testDrops(e *env) {
	t := e.t
	g := e.create("/a")
	t0 := e.clock.Now()
	t1 := t0.Add(time.Minute)
	e.write(store.Batch{Drops: []store.Drop{
		{Reason: store.DropNoGroup, Count: 2, At: t0},
		{Reason: store.DropGroupStopped, GroupID: g.ID, Count: 1, At: t0},
		{Reason: store.DropQueueFull, GroupID: g.ID, Count: 4, At: t0},
		{Reason: store.DropStorageFull, Count: 1, At: t0},
		{Reason: store.DropConnectionLimit, Count: 7, At: t0},
		{Reason: store.DropMalformed, Count: 2, At: t0},
		{Reason: store.DropIncomplete, Count: 3, At: t1},
		{Reason: store.DropStoreError, GroupID: g.ID, Count: 6, At: t1},
		{Reason: store.DropTLSHandshake, Count: 8, At: t1},
	}})
	e.write(store.Batch{Drops: []store.Drop{
		{Reason: store.DropNoGroup, Count: 3, At: t1},
		{Reason: store.DropGroupStopped, GroupID: g.ID, Count: 1, At: t0.Add(-time.Hour)},
	}})
	drops, err := e.s.Drops(e.ctx())
	if err != nil {
		t.Fatal(err)
	}
	want := map[store.DropReason]store.Drop{
		store.DropNoGroup:         {Reason: store.DropNoGroup, Count: 5, At: t1},
		store.DropGroupStopped:    {Reason: store.DropGroupStopped, GroupID: g.ID, Count: 2, At: t0},
		store.DropQueueFull:       {Reason: store.DropQueueFull, GroupID: g.ID, Count: 4, At: t0},
		store.DropStorageFull:     {Reason: store.DropStorageFull, Count: 1, At: t0},
		store.DropConnectionLimit: {Reason: store.DropConnectionLimit, Count: 7, At: t0},
		store.DropMalformed:       {Reason: store.DropMalformed, Count: 2, At: t0},
		store.DropIncomplete:      {Reason: store.DropIncomplete, Count: 3, At: t1},
		store.DropStoreError:      {Reason: store.DropStoreError, GroupID: g.ID, Count: 6, At: t1},
		store.DropTLSHandshake:    {Reason: store.DropTLSHandshake, Count: 8, At: t1},
	}
	if len(drops) != len(want) {
		t.Fatalf("Drops = %+v", drops)
	}
	for _, d := range drops {
		w := want[d.Reason]
		if d.GroupID != w.GroupID || d.Count != w.Count || !d.At.Equal(w.At) {
			t.Errorf("drop %s = %+v, want %+v", d.Reason, d, w)
		}
	}

	for name, d := range map[string]store.Drop{
		"unknown reason":            {Reason: "other", Count: 1, At: t0},
		"stopped without group":     {Reason: store.DropGroupStopped, Count: 1, At: t0},
		"limit without group":       {Reason: store.DropLimitReached, Count: 1, At: t0},
		"store error without group": {Reason: store.DropStoreError, Count: 1, At: t0},
		"no group with group":       {Reason: store.DropNoGroup, GroupID: g.ID, Count: 1, At: t0},
		"connection with group":     {Reason: store.DropConnectionLimit, GroupID: g.ID, Count: 1, At: t0},
		"malformed with group":      {Reason: store.DropMalformed, GroupID: g.ID, Count: 1, At: t0},
		"incomplete with group":     {Reason: store.DropIncomplete, GroupID: g.ID, Count: 1, At: t0},
		"handshake with group":      {Reason: store.DropTLSHandshake, GroupID: g.ID, Count: 1, At: t0},
		"zero count":                {Reason: store.DropNoGroup, At: t0},
		"negative count":            {Reason: store.DropNoGroup, Count: -1, At: t0},
		"without time":              {Reason: store.DropNoGroup, Count: 1},
		"negative group":            {Reason: store.DropQueueFull, GroupID: -1, Count: 1, At: t0},
	} {
		_, err := e.s.WriteBatch(e.ctx(), store.Batch{Drops: []store.Drop{d}})
		wantErr(t, err, store.ErrInvalid, name)
	}
}

func testBatchIsAtomic(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	good := Req(w, e.clock.Now(), 1)
	for name, mutate := range map[string]func(*store.Request){
		"head larger than its size": func(r *store.Request) { r.HeadSize = int64(len(r.Head)) - 1 },
		"body larger than its size": func(r *store.Request) { r.Body = []byte("abc"); r.BodySize = 2 },
		"no window":                 func(r *store.Request) { r.WindowID = 0 },
		"no time":                   func(r *store.Request) { r.ReceivedAt = time.Time{} },
		"no peer":                   func(r *store.Request) { r.PeerAddr = "" },
		"peer not UTF-8":            func(r *store.Request) { r.PeerAddr = "\xff" },
		"status":                    func(r *store.Request) { r.ResponseStatus = 99 },
	} {
		bad := Req(w, e.clock.Now(), 2)
		mutate(&bad)
		_, err := e.s.WriteBatch(e.ctx(), store.Batch{
			Requests: []store.Request{good, bad},
			Drops:    []store.Drop{{Reason: store.DropNoGroup, Count: 1, At: e.clock.Now()}},
		})
		wantErr(t, err, store.ErrInvalid, name)
	}
	if list := e.list(store.RequestFilter{Limit: 10}); len(list) != 0 {
		t.Errorf("%d requests stored from rejected batches", len(list))
	}
	if got := e.window(w.ID); got.Captured != 0 {
		t.Errorf("captured = %d after rejected batches", got.Captured)
	}
	if drops, _ := e.s.Drops(e.ctx()); len(drops) != 0 {
		t.Errorf("Drops = %+v after rejected batches", drops)
	}
}

func (e *env) list(f store.RequestFilter) []store.RequestSummary {
	e.t.Helper()
	list, err := e.s.Requests(e.ctx(), f)
	if err != nil {
		e.t.Fatalf("Requests(%+v): %v", f, err)
	}
	return list
}

func testListRequests(e *env) {
	t := e.t
	a, b := e.create("/a"), e.create("/b")
	wa, wb := e.start(a.ID), e.start(b.ID)
	var reqs []store.Request
	for i := range 6 {
		w := wa
		if i%2 == 1 {
			w = wb
		}
		reqs = append(reqs, Req(w, e.clock.Advance(time.Second), i))
	}
	ids := e.write(store.Batch{Requests: reqs})

	idsOf := func(list []store.RequestSummary) []int64 {
		var out []int64
		for _, r := range list {
			out = append(out, r.ID)
		}
		return out
	}
	all := e.list(store.RequestFilter{Limit: 100})
	if got, want := idsOf(all), []int64{ids[5], ids[4], ids[3], ids[2], ids[1], ids[0]}; !slices.Equal(got, want) {
		t.Errorf("all = %v, want %v", got, want)
	}
	if !bytes.Equal(all[0].Target, reqs[5].Target) || all[0].HeadSize != reqs[5].HeadSize {
		t.Errorf("summary = %+v", all[0])
	}
	if got, want := idsOf(e.list(store.RequestFilter{GroupID: a.ID, Limit: 100})), []int64{ids[4], ids[2], ids[0]}; !slices.Equal(got, want) {
		t.Errorf("group a = %v, want %v", got, want)
	}
	page := e.list(store.RequestFilter{Limit: 2})
	if got, want := idsOf(page), []int64{ids[5], ids[4]}; !slices.Equal(got, want) {
		t.Errorf("first page = %v, want %v", got, want)
	}
	next := e.list(store.RequestFilter{Limit: 2, BeforeID: page[1].ID})
	if got, want := idsOf(next), []int64{ids[3], ids[2]}; !slices.Equal(got, want) {
		t.Errorf("second page = %v, want %v", got, want)
	}
	if got, want := idsOf(e.list(store.RequestFilter{GroupID: b.ID, BeforeID: ids[5], Limit: 1})), []int64{ids[3]}; !slices.Equal(got, want) {
		t.Errorf("group b after %d = %v, want %v", ids[5], got, want)
	}
	if got, want := idsOf(e.list(store.RequestFilter{AfterID: ids[2], Limit: 100})), []int64{ids[5], ids[4], ids[3]}; !slices.Equal(got, want) {
		t.Errorf("after %d = %v, want %v", ids[2], got, want)
	}
	if got, want := idsOf(e.list(store.RequestFilter{AfterID: ids[1], Limit: 2})), []int64{ids[5], ids[4]}; !slices.Equal(got, want) {
		t.Errorf("after %d, limit 2 = %v, want the newest two %v", ids[1], got, want)
	}
	if got, want := idsOf(e.list(store.RequestFilter{GroupID: a.ID, AfterID: ids[0], BeforeID: ids[4], Limit: 100})), []int64{ids[2]}; !slices.Equal(got, want) {
		t.Errorf("group a between %d and %d = %v, want %v", ids[0], ids[4], got, want)
	}
	if empty := e.list(store.RequestFilter{AfterID: ids[5], Limit: 5}); len(empty) != 0 {
		t.Errorf("after the newest = %v, want an empty list", idsOf(empty))
	}
	for _, r := range all {
		if r.Shortened {
			t.Errorf("short request %d marked as shortened", r.ID)
		}
	}
	if empty := e.list(store.RequestFilter{GroupID: 999, Limit: 5}); empty == nil || len(empty) != 0 {
		t.Errorf("unknown group = %#v, want an empty list", empty)
	}

	for name, f := range map[string]store.RequestFilter{
		"limit 0":         {},
		"limit too big":   {Limit: store.MaxListRequests + 1},
		"negative group":  {GroupID: -1, Limit: 1},
		"negative before": {BeforeID: -1, Limit: 1},
		"negative after":  {AfterID: -1, Limit: 1},
	} {
		_, err := e.s.Requests(e.ctx(), f)
		wantErr(t, err, store.ErrInvalid, name)
	}
}

// testConcurrentBatches writes from several goroutines into windows that
// fill up, while groups are started and stopped. The counts must add up:
// every request is either stored or counted as beyond the limit.
func testConcurrentBatches(e *env) {
	t := e.t
	const (
		groups = 3
		// Fewer places than requests, so that some go beyond the limit.
		limit     = 30
		writers   = 4
		batches   = 10
		batchSize = 3
	)
	var windows []store.Window
	for i := range groups {
		g := e.createLimit(fmt.Sprintf("/g%d", i), limit)
		windows = append(windows, e.start(g.ID))
	}

	var wg sync.WaitGroup
	errs := make(chan error, writers+1)
	for wr := range writers {
		wg.Go(func() {
			for n := range batches {
				var b store.Batch
				for k := range batchSize {
					w := windows[(wr+n+k)%groups]
					b.Requests = append(b.Requests, Req(w, e.clock.Now(), wr*1000+n*10+k))
				}
				if _, err := e.s.WriteBatch(e.ctx(), b); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	wg.Go(func() {
		for range batches {
			if _, err := e.s.Groups(e.ctx()); err != nil {
				errs <- err
				return
			}
			if err := e.s.StopAll(e.ctx()); err != nil {
				errs <- err
				return
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	total := writers * batches * batchSize
	stored := len(e.list(store.RequestFilter{Limit: store.MaxListRequests}))
	var captured int
	for _, w := range windows {
		got := e.window(w.ID)
		if got.Captured > limit {
			t.Errorf("window %d captured %d, limit %d", w.ID, got.Captured, limit)
		}
		captured += got.Captured
	}
	var dropped int64
	drops, err := e.s.Drops(e.ctx())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range drops {
		dropped += d.Count
	}
	if dropped == 0 || stored != groups*limit {
		t.Errorf("stored %d with %d dropped; the test must fill every window", stored, dropped)
	}
	if stored != captured || int64(stored)+dropped != int64(total) {
		t.Errorf("stored %d, captured %d, dropped %d, total %d", stored, captured, dropped, total)
	}
}

// testListBoundsValues checks that a list cuts long values, so that a list
// of hostile requests with huge heads stays small, and that the full
// request still has them whole.
func testListBoundsValues(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	long := Req(w, e.clock.Now(), 1)
	long.Target = bytes.Repeat([]byte{'t'}, 3*store.MaxListValueBytes)
	long.Path = bytes.Repeat([]byte{'p'}, store.MaxListValueBytes+2)
	long.Host = bytes.Repeat([]byte{'h'}, store.MaxListValueBytes+1)
	long.Head = append(append([]byte("GET "), long.Target...), " HTTP/1.1\r\n\r\n"...)
	long.HeadSize = int64(len(long.Head))
	unreadable := Req(w, e.clock.Now(), 2)
	unreadable.Proto, unreadable.Method, unreadable.Target = nil, nil, nil
	unreadable.Host = []byte{}
	ids := e.write(store.Batch{Requests: []store.Request{long, unreadable}})

	list := e.list(store.RequestFilter{Limit: 10})
	if len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
	got := list[1]
	if got.ID != ids[0] || !got.Shortened {
		t.Errorf("long request: id %d, shortened %v", got.ID, got.Shortened)
	}
	if !bytes.Equal(got.Target, long.Target[:store.MaxListValueBytes]) ||
		!bytes.Equal(got.Path, long.Path[:store.MaxListValueBytes]) ||
		!bytes.Equal(got.Host, long.Host[:store.MaxListValueBytes]) || !bytes.Equal(got.Method, long.Method) {
		t.Errorf("list values: target %d bytes, path %d bytes, host %d bytes, method %q",
			len(got.Target), len(got.Path), len(got.Host), got.Method)
	}
	short := list[0]
	if short.Shortened || short.Target != nil || short.Proto != nil || short.Host == nil || len(short.Host) != 0 {
		t.Errorf("list keeps nil and empty apart: target nil %v, proto nil %v, host nil %v len %d", short.Target == nil, short.Proto == nil, short.Host == nil, len(short.Host))
	}

	full, err := e.s.Request(e.ctx(), ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if full.Shortened || !bytes.Equal(full.Target, long.Target) || !bytes.Equal(full.Path, long.Path) ||
		!bytes.Equal(full.Host, long.Host) {
		t.Errorf("full request: shortened %v, target %d bytes, host %d bytes", full.Shortened, len(full.Target), len(full.Host))
	}
}

func (e *env) storedBytes() int64 {
	e.t.Helper()
	n, err := e.s.StoredBytes(e.ctx())
	if err != nil {
		e.t.Fatalf("StoredBytes: %v", err)
	}
	return n
}

func testStoredBytes(e *env) {
	t := e.t
	if n := e.storedBytes(); n != 0 {
		t.Fatalf("empty store: %d bytes", n)
	}
	a := e.create("/a")
	b := e.create("/b")
	wa, wb := e.start(a.ID), e.start(b.ID)

	r1 := Req(wa, e.clock.Now(), 1)
	r1.Body, r1.BodySize = []byte("hello"), 900 // only stored bytes count
	r1.Trailing, r1.TrailingSize = []byte("tail"), 4
	r2 := Req(wb, e.clock.Now(), 2)
	e.write(store.Batch{Requests: []store.Request{r1, r2}})

	want := int64(len(r1.Head) + len(r1.Body) + len(r1.Trailing) + len(r2.Head))
	if n := e.storedBytes(); n != want {
		t.Errorf("stored bytes = %d, want %d", n, want)
	}
	if _, err := e.s.DeleteGroup(e.ctx(), a.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.storedBytes(); n != int64(len(r2.Head)) {
		t.Errorf("after deleting a group: %d bytes, want %d", n, len(r2.Head))
	}
}

func testTrailingBounds(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	tooLong := Req(w, e.clock.Now(), 1)
	tooLong.Trailing = bytes.Repeat([]byte("x"), store.MaxTrailingBytes+1)
	tooLong.TrailingSize = int64(len(tooLong.Trailing))
	_, err := e.s.WriteBatch(e.ctx(), store.Batch{Requests: []store.Request{tooLong}})
	wantErr(t, err, store.ErrInvalid, "too many trailing bytes")

	tooSmall := Req(w, e.clock.Now(), 2)
	tooSmall.Trailing, tooSmall.TrailingSize = []byte("abc"), 2
	_, err = e.s.WriteBatch(e.ctx(), store.Batch{Requests: []store.Request{tooSmall}})
	wantErr(t, err, store.ErrInvalid, "trailing size below the stored bytes")

	exact := Req(w, e.clock.Now(), 3)
	exact.Trailing = bytes.Repeat([]byte("x"), store.MaxTrailingBytes)
	exact.TrailingSize = 1 << 20
	if ids := e.write(store.Batch{Requests: []store.Request{exact}}); ids[0] == 0 {
		t.Error("request with the maximum of trailing bytes was not stored")
	}
}

func tlsEqual(t *testing.T, got, want *store.TLS) {
	t.Helper()
	switch {
	case got == nil && want == nil:
	case got == nil || want == nil:
		t.Errorf("tls = %+v, want %+v", got, want)
	case got.Version != want.Version || got.CipherSuite != want.CipherSuite || got.JA4 != want.JA4 ||
		!bytes.Equal(got.ServerName, want.ServerName) || (got.ServerName == nil) != (want.ServerName == nil):
		t.Errorf("tls = %+v, want %+v", *got, *want)
	}
}

// helloEqual compares the lists of two ClientHellos; an empty list and a
// nil list are the same.
func helloEqual(t *testing.T, got, want *store.ClientHello) {
	t.Helper()
	switch {
	case got == nil && want == nil:
	case got == nil || want == nil:
		t.Errorf("hello = %+v, want %+v", got, want)
	case !slices.Equal(got.CipherSuites, want.CipherSuites) || !slices.Equal(got.Extensions, want.Extensions) ||
		!slices.Equal(got.SignatureSchemes, want.SignatureSchemes):
		t.Errorf("hello = %+v, want %+v", *got, *want)
	}
}

func alpnEqual(a, b [][]byte) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func testTLS(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)

	full := Req(w, e.clock.Now(), 1)
	// Hostile bytes in the server name and the protocols stay bytes, and
	// a protocol of 255 bytes keeps its length.
	full.TLS = &store.TLS{Version: 0x0301, CipherSuite: 0x000a, ServerName: []byte("ex\x00\xffample\x1b[31m")}
	full.ALPN = [][]byte{[]byte("h2"), {0x00, 0xff}, bytes.Repeat([]byte("p"), 255), []byte("http/1.1")}
	noSNI := Req(w, e.clock.Now(), 2)
	noSNI.TLS = &store.TLS{Version: 0x0304, CipherSuite: 0x1301}
	plain := Req(w, e.clock.Now(), 3)
	ids := e.write(store.Batch{Requests: []store.Request{full, noSNI, plain}})

	for i, want := range []store.Request{full, noSNI, plain} {
		got, err := e.s.Request(e.ctx(), ids[i])
		if err != nil {
			t.Fatal(err)
		}
		want.ID = ids[i]
		requestEqual(t, got, want)
	}

	list := e.list(store.RequestFilter{Limit: 10})
	if len(list) != 3 {
		t.Fatalf("list = %+v", list)
	}
	tlsEqual(t, list[2].TLS, full.TLS)
	tlsEqual(t, list[1].TLS, noSNI.TLS)
	tlsEqual(t, list[0].TLS, nil)

	want := int64(len(full.Head)+len(noSNI.Head)+len(plain.Head)) + full.TLSBytes()
	if n := e.storedBytes(); n != want {
		t.Errorf("stored bytes = %d, want %d with the server name and protocols", n, want)
	}

	// A long server name is cut in lists like the other values.
	long := Req(w, e.clock.Now(), 4)
	long.TLS = &store.TLS{Version: 0x0303, CipherSuite: 0xc02b, ServerName: bytes.Repeat([]byte("s"), store.MaxListValueBytes+1)}
	e.write(store.Batch{Requests: []store.Request{long}})
	top := e.list(store.RequestFilter{Limit: 1})[0]
	if !top.Shortened || top.TLS == nil || len(top.TLS.ServerName) != store.MaxListValueBytes {
		t.Errorf("long server name in a list: shortened %v, tls %+v", top.Shortened, top.TLS)
	}
}

func testTLSBounds(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	bad := map[string]func(*store.Request){
		"protocols without TLS": func(r *store.Request) { r.ALPN = [][]byte{[]byte("h2")} },
		"empty server name":     func(r *store.Request) { r.TLS = &store.TLS{Version: 0x0303, ServerName: []byte{}} },
		"empty protocol list":   func(r *store.Request) { r.TLS, r.ALPN = &store.TLS{Version: 0x0303}, [][]byte{} },
		"empty protocol":        func(r *store.Request) { r.TLS, r.ALPN = &store.TLS{Version: 0x0303}, [][]byte{{}} },
		"protocol of 256 bytes": func(r *store.Request) {
			r.TLS, r.ALPN = &store.TLS{Version: 0x0303}, [][]byte{bytes.Repeat([]byte("p"), 256)}
		},
		"more than the ClientHello holds": func(r *store.Request) {
			r.TLS = &store.TLS{Version: 0x0303, ServerName: bytes.Repeat([]byte("s"), store.MaxTLSBytes-1)}
			r.ALPN = [][]byte{[]byte("h2")}
		},
	}
	for name, mutate := range bad {
		r := Req(w, e.clock.Now(), 1)
		mutate(&r)
		_, err := e.s.WriteBatch(e.ctx(), store.Batch{Requests: []store.Request{r}})
		wantErr(t, err, store.ErrInvalid, name)
	}
	exact := Req(w, e.clock.Now(), 2)
	exact.TLS = &store.TLS{Version: 0x0303, ServerName: bytes.Repeat([]byte("s"), store.MaxTLSBytes-3)}
	exact.ALPN = [][]byte{[]byte("h2")}
	if ids := e.write(store.Batch{Requests: []store.Request{exact}}); ids[0] == 0 {
		t.Error("request with the maximum of TLS bytes was not stored")
	}
}

func testProxy(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	direct := Req(w, e.clock.Now(), 1)
	direct.ClientAddr = "192.0.2.1"
	believed := Req(w, e.clock.Now(), 2)
	believed.PeerAddr = "10.0.0.5:4711"
	believed.ClientAddr = "2001:db8::17"
	believed.Proxy = &store.Proxy{Header: "forwarded", Proto: "https", Host: "[2001:db8::1]:8443"}
	unknown := Req(w, e.clock.Now(), 3)
	unknown.PeerAddr = "10.0.0.5:4712"
	unknown.Proxy = &store.Proxy{Header: "x-forwarded-for", Problem: "hidden", Host: "shop.example_1.net"}
	sameClient := Req(w, e.clock.Now(), 4)
	sameClient.PeerAddr = "10.0.0.6:1"
	sameClient.ClientAddr = "192.0.2.1"
	sameClient.Proxy = &store.Proxy{Header: "x-real-ip"}
	noAddr := Req(w, e.clock.Now(), 5)
	reqs := []store.Request{direct, believed, unknown, sameClient, noAddr}
	ids := e.write(store.Batch{Requests: reqs})
	for i, want := range reqs {
		got, err := e.s.Request(e.ctx(), ids[i])
		if err != nil {
			t.Fatal(err)
		}
		want.ID = ids[i]
		requestEqual(t, got, want)
	}
	list := e.list(store.RequestFilter{Limit: 10})
	if len(list) != len(reqs) || list[3].ClientAddr != "2001:db8::17" || list[3].Proxy == nil || list[3].Proxy.Proto != "https" ||
		list[4].Proxy != nil {
		t.Errorf("list = %+v", list)
	}
	for client, want := range map[string][]int64{
		"192.0.2.1": {ids[3], ids[0]}, "2001:db8::17": {ids[1]}, "10.0.0.5": nil,
	} {
		var got []int64
		for _, r := range e.list(store.RequestFilter{Limit: 10, Client: client}) {
			got = append(got, r.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("filter %s = %v, want %v", client, got, want)
		}
	}
	for _, c := range []string{"x", "::ffff:192.0.2.1", "2001:DB8::17", "192.0.2.1' OR '1'='1", "fe80::1%eth0"} {
		_, err := e.s.Requests(e.ctx(), store.RequestFilter{Limit: 10, Client: c})
		wantErr(t, err, store.ErrInvalid, "filter "+c)
	}
}

func testProxyBounds(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	bad := map[string]func(*store.Request){
		"client not an address":   func(r *store.Request) { r.ClientAddr = "example.com" },
		"client with zone":        func(r *store.Request) { r.ClientAddr = "fe80::1%eth0" },
		"client mapped":           func(r *store.Request) { r.ClientAddr = "::ffff:192.0.2.1" },
		"client in capitals":      func(r *store.Request) { r.ClientAddr = "2001:DB8::1" },
		"header empty":            func(r *store.Request) { r.Proxy.Header = "" },
		"header in capitals":      func(r *store.Request) { r.Proxy.Header = "X-Forwarded-For" },
		"header with space":       func(r *store.Request) { r.Proxy.Header = "x forwarded" },
		"header with separator":   func(r *store.Request) { r.Proxy.Header = "x:forwarded" },
		"unknown problem":         func(r *store.Request) { r.Proxy.Problem = "spoofed"; r.ClientAddr = "" },
		"problem and client":      func(r *store.Request) { r.Proxy.Problem = "missing" },
		"neither problem nor one": func(r *store.Request) { r.ClientAddr = "" },
		"other scheme":            func(r *store.Request) { r.Proxy.Proto = "ftp" },
		"host with markup":        func(r *store.Request) { r.Proxy.Host = "<b>" },
		"host with escape":        func(r *store.Request) { r.Proxy.Host = "a\x1b" },
		"host too long":           func(r *store.Request) { r.Proxy.Host = strings.Repeat("a", 260) },
	}
	for name, mutate := range bad {
		r := Req(w, e.clock.Now(), 1)
		r.ClientAddr = "192.0.2.9"
		r.Proxy = &store.Proxy{Header: "x-forwarded-for", Proto: "http", Host: "a.example"}
		mutate(&r)
		_, err := e.s.WriteBatch(e.ctx(), store.Batch{Requests: []store.Request{r}})
		wantErr(t, err, store.ErrInvalid, name)
	}
	longest := Req(w, e.clock.Now(), 2)
	longest.ClientAddr = "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"
	longest.Proxy = &store.Proxy{Header: strings.Repeat("x", 64), Host: strings.Repeat("a", 253) + ":65535"}
	if ids := e.write(store.Batch{Requests: []store.Request{longest}}); ids[0] == 0 {
		t.Error("request with the longest proxy values was not stored")
	}
}

// ja4Req returns a request over TLS with a fingerprint and its lists.
func ja4Req(w store.Window, at time.Time, n int, fp string) store.Request {
	r := Req(w, at, n)
	r.TLS = &store.TLS{Version: 0x0304, CipherSuite: 0x1301, JA4: fp}
	r.Hello = &store.ClientHello{
		// GREASE values, code points no one assigned and the largest
		// value are kept as sent, in their order.
		CipherSuites:     []uint16{0x1a1a, 0x1301, 0xffff, 0x0000, 0x00ff},
		Extensions:       []uint16{0x0000, 0x0010, 0xfe0d, 0x2a2a},
		SignatureSchemes: []uint16{0x0804, 0x0403},
	}
	return r
}

func testJA4(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	const fpA, fpB = "t13d1516h2_8daaf6152771_e5627efa2ab1", "t12i0201H2_000000000000_000000000000"

	a := ja4Req(w, e.clock.Now(), 1, fpA)
	// Empty lists stay lists: the ClientHello had none of them.
	b := ja4Req(w, e.clock.Now(), 2, fpB)
	b.Hello = &store.ClientHello{CipherSuites: []uint16{}, Extensions: []uint16{}, SignatureSchemes: []uint16{}}
	// Over TLS, but the fingerprint was not computed.
	off := Req(w, e.clock.Now(), 3)
	off.TLS = &store.TLS{Version: 0x0303, CipherSuite: 0xc02f}
	a2 := ja4Req(w, e.clock.Now(), 4, fpA)
	plain := Req(w, e.clock.Now(), 5)
	reqs := []store.Request{a, b, off, a2, plain}
	ids := e.write(store.Batch{Requests: reqs})

	for i, want := range reqs {
		got, err := e.s.Request(e.ctx(), ids[i])
		if err != nil {
			t.Fatal(err)
		}
		want.ID = ids[i]
		requestEqual(t, got, want)
		if want.Hello != nil && (got.Hello.CipherSuites == nil || got.Hello.Extensions == nil || got.Hello.SignatureSchemes == nil) {
			t.Errorf("request %d: an empty list came back as nil: %+v", i, *got.Hello)
		}
	}

	// Lists carry the fingerprint, not the lists it comes from.
	list := e.list(store.RequestFilter{Limit: 10})
	if len(list) != len(reqs) || list[1].TLS == nil || list[1].TLS.JA4 != fpA || list[2].TLS.JA4 != "" {
		t.Errorf("list = %+v", list)
	}

	for fp, want := range map[string][]int64{fpA: {ids[3], ids[0]}, fpB: {ids[1]}, "t13d0000h2_000000000000_000000000000": nil} {
		got := e.list(store.RequestFilter{Limit: 10, JA4: fp})
		var gotIDs []int64
		for _, r := range got {
			gotIDs = append(gotIDs, r.ID)
		}
		if !slices.Equal(gotIDs, want) {
			t.Errorf("filter %s = %v, want %v", fp, gotIDs, want)
		}
	}
	// The filter combines with the others.
	if got := e.list(store.RequestFilter{Limit: 10, JA4: fpA, BeforeID: ids[3]}); len(got) != 1 || got[0].ID != ids[0] {
		t.Errorf("filter with before = %+v", got)
	}

	want := int64(0)
	for _, r := range reqs {
		want += int64(len(r.Head)) + r.TLSBytes()
	}
	if n := e.storedBytes(); n != want {
		t.Errorf("stored bytes = %d, want %d with the fingerprints and their lists", n, want)
	}

	for _, fp := range []string{"x", "t13d1516h2_8daaf6152771_e5627efa2ab1' OR '1'='1", "T13d1516h2_8daaf6152771_e5627efa2ab1"} {
		_, err := e.s.Requests(e.ctx(), store.RequestFilter{Limit: 10, JA4: fp})
		wantErr(t, err, store.ErrInvalid, "filter "+fp)
	}
}

func testJA4Bounds(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	const fp = "t13d1516h2_8daaf6152771_e5627efa2ab1"
	bad := map[string]func(*store.Request){
		"lists without TLS":         func(r *store.Request) { r.TLS = nil },
		"fingerprint without lists": func(r *store.Request) { r.Hello = nil },
		"lists without fingerprint": func(r *store.Request) { r.TLS.JA4 = "" },
		"fingerprint of another form": func(r *store.Request) {
			r.TLS.JA4 = "t13d1516h2_8daaf6152771_e5627efa2ab1\x00"
		},
		"fingerprint with markup": func(r *store.Request) { r.TLS.JA4 = "<b>3d1516h2_8daaf6152771_e5627efa2ab1" },
		"more than the ClientHello holds": func(r *store.Request) {
			r.Hello.CipherSuites = make([]uint16, store.MaxTLSBytes/2)
		},
	}
	for name, mutate := range bad {
		r := ja4Req(w, e.clock.Now(), 1, fp)
		mutate(&r)
		_, err := e.s.WriteBatch(e.ctx(), store.Batch{Requests: []store.Request{r}})
		wantErr(t, err, store.ErrInvalid, name)
	}
	exact := ja4Req(w, e.clock.Now(), 2, fp)
	exact.TLS.ServerName = []byte("ss")
	exact.Hello.CipherSuites = make([]uint16, (store.MaxTLSBytes-len(fp)-2-2*6)/2)
	if exact.TLSBytes() != store.MaxTLSBytes {
		t.Fatalf("test request keeps %d bytes of its ClientHello, want %d", exact.TLSBytes(), store.MaxTLSBytes)
	}
	if ids := e.write(store.Batch{Requests: []store.Request{exact}}); ids[0] == 0 {
		t.Error("request with the maximum of TLS bytes was not stored")
	}
}

func testSettings(e *env) {
	t := e.t
	got, err := e.s.Settings(e.ctx())
	if err != nil {
		t.Fatal(err)
	}
	if !got.JA4 {
		t.Errorf("defaults = %+v, want JA4 on", got)
	}
	for _, want := range []store.Settings{{JA4: false}, {JA4: false}, {JA4: true}} {
		out, err := e.s.UpdateSettings(e.ctx(), want)
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("update returned %+v, want %+v", out, want)
		}
		if got, err := e.s.Settings(e.ctx()); err != nil || got != want {
			t.Errorf("settings = %+v, %v, want %+v", got, err, want)
		}
	}
}
