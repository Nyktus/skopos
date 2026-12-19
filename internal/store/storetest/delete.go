// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/store"
)

// PurgeAll calls Purge until nothing is left.
func PurgeAll(t *testing.T, s store.Store) {
	t.Helper()
	for range 100_000 {
		state, err := s.Purge(t.Context())
		if err != nil {
			t.Fatalf("Purge: %v", err)
		}
		switch state {
		case store.PurgeDone:
			return
		case store.PurgeBlocked:
			time.Sleep(time.Millisecond)
		case store.PurgeMore:
		}
	}
	t.Fatal("Purge does not come to an end")
}

func testDeleteRequests(e *env) {
	t := e.t
	g := e.create("/a")
	w := e.start(g.ID)
	var reqs []store.Request
	for i := range 4 {
		r := Req(w, e.clock.Now(), i)
		r.Body, r.BodySize, r.BodyStored = []byte("body"), 4, 4
		r.Trailing, r.TrailingSize = []byte("next"), 4
		reqs = append(reqs, r)
	}
	ids := e.write(store.Batch{Requests: reqs})
	var entries []store.IndexEntry
	for _, id := range ids {
		entries = append(entries, store.IndexEntry{RequestID: id, Findings: []string{"xss"}, Anomalies: []string{"bare_lf"}, HeadText: "needle", BodyText: "body"})
	}
	e.index(1, entries...)
	before := e.storedBytes()

	// One ID twice and one that never was: both are no error.
	n, err := e.s.DeleteRequests(e.ctx(), []int64{ids[2], ids[0], ids[2], ids[3] + 100})
	if err != nil || n != 2 {
		t.Fatalf("DeleteRequests = %d, %v, want 2", n, err)
	}
	for _, i := range []int{0, 2} {
		_, err := e.s.Request(e.ctx(), ids[i])
		wantErr(t, err, store.ErrNotFound, "deleted request")
	}
	left := []int64{ids[3], ids[1]}
	for what, f := range map[string]store.RequestFilter{
		"list": {Limit: 10}, "search": {Limit: 10, Search: "needle"}, "body search": {Limit: 10, Search: "body"},
		"finding": {Limit: 10, Finding: "xss"}, "anomaly": {Limit: 10, Anomaly: "bare_lf"}, "group": {Limit: 10, GroupID: g.ID},
	} {
		if got := e.ids(e.list(f)); !slices.Equal(got, left) {
			t.Errorf("%s after deleting = %v, want %v", what, got, left)
		}
	}
	r, err := e.s.Request(e.ctx(), ids[1])
	if err != nil || !bytes.Equal(r.Body, []byte("body")) || !bytes.Equal(r.Trailing, []byte("next")) {
		t.Errorf("a request that was not deleted changed: %+v, %v", r, err)
	}
	if got := e.storedBytes(); got != before/2 {
		t.Errorf("stored bytes = %d, want %d", got, before/2)
	}
	if got := e.requestCounts(); !maps.Equal(got, map[int64]int64{g.ID: 2}) {
		t.Errorf("request counts = %v", got)
	}
	// The window keeps what it counted: deleting makes no room in it.
	if got := e.window(w.ID); got.Captured != 4 || !got.StoppedAt.IsZero() {
		t.Errorf("window after deleting = %+v", got)
	}

	n, err = e.s.DeleteRequests(e.ctx(), []int64{ids[0], ids[2]})
	if err != nil || n != 0 {
		t.Errorf("deleting again = %d, %v, want 0", n, err)
	}
	// Not even the ID of the newest request is given out again.
	if n, err := e.s.DeleteRequests(e.ctx(), []int64{ids[3]}); err != nil || n != 1 {
		t.Fatalf("DeleteRequests = %d, %v", n, err)
	}
	if next := e.write(store.Batch{Requests: []store.Request{Req(w, e.clock.Now(), 9)}}); next[0] <= ids[3] {
		t.Errorf("ID %d was used again after %d was deleted", next[0], ids[3])
	}
}

func testDeleteRequestsBounds(e *env) {
	t := e.t
	tooMany := make([]int64, store.MaxListRequests+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	for what, ids := range map[string][]int64{"none": nil, "too many": tooMany, "zero": {1, 0}, "negative": {-1}} {
		_, err := e.s.DeleteRequests(e.ctx(), ids)
		wantErr(t, err, store.ErrInvalid, what)
	}
	if n, err := e.s.DeleteRequests(e.ctx(), tooMany[:store.MaxListRequests]); err != nil || n != 0 {
		t.Errorf("the largest selection = %d, %v", n, err)
	}
}

// testEmptyGroup empties a group with more requests than one transaction
// takes, and larger ones.
func testEmptyGroup(e *env) {
	t := e.t
	other := e.create("/other")
	kept := e.write(store.Batch{Requests: []store.Request{Req(e.start(other.ID), e.clock.Now(), 1)}})
	g := e.createLimit("/a", 2000)
	w := e.start(g.ID)
	var reqs []store.Request
	for i := range 1203 {
		r := Req(w, e.clock.Now(), i)
		if i < 5 {
			r.Body = bytes.Repeat([]byte("x"), 3<<20)
			r.BodySize, r.BodyStored = int64(len(r.Body)), int64(len(r.Body))
		}
		reqs = append(reqs, r)
	}
	e.write(store.Batch{
		Requests: reqs,
		Drops:    []store.Drop{{Reason: store.DropGroupStopped, GroupID: g.ID, Count: 2, At: e.clock.Now()}},
	})
	before := e.groups()
	drops, err := e.s.Drops(e.ctx())
	if err != nil {
		t.Fatal(err)
	}

	n, err := e.s.EmptyGroup(e.ctx(), g.ID)
	if err != nil || n != int64(len(reqs)) {
		t.Fatalf("EmptyGroup = %d, %v, want %d", n, err, len(reqs))
	}
	if got := e.requestCounts(); !maps.Equal(got, map[int64]int64{other.ID: 1}) {
		t.Errorf("request counts = %v", got)
	}
	if got := e.ids(e.list(store.RequestFilter{Limit: 10})); !slices.Equal(got, kept) {
		t.Errorf("list = %v, want %v", got, kept)
	}
	// Settings, order and the running window with its count are the same.
	if got := e.groups(); !reflect.DeepEqual(got, before) {
		t.Errorf("groups = %+v, want %+v", got, before)
	}
	if got, err := e.s.Drops(e.ctx()); err != nil || !slices.Equal(got, drops) {
		t.Errorf("drops = %+v, %v, want %+v", got, err, drops)
	}
	// The group goes on recording in the same window.
	if ids := e.write(store.Batch{Requests: []store.Request{Req(w, e.clock.Now(), 1)}}); ids[0] == 0 {
		t.Error("the window took no request after the group was emptied")
	}
	if got := e.window(w.ID).Captured; got != len(reqs)+1 {
		t.Errorf("captured = %d, want %d", got, len(reqs)+1)
	}
	if n, err := e.s.EmptyGroup(e.ctx(), g.ID); err != nil || n != 1 {
		t.Errorf("emptying again = %d, %v", n, err)
	}
	if n, err := e.s.EmptyGroup(e.ctx(), g.ID); err != nil || n != 0 {
		t.Errorf("emptying an empty group = %d, %v", n, err)
	}
	_, err = e.s.EmptyGroup(e.ctx(), g.ID+100)
	wantErr(t, err, store.ErrNotFound, "emptying a group that does not exist")
}

// testPurge: purging changes nothing that can be read, and the search finds
// the rest as before.
func testPurge(e *env) {
	t := e.t
	PurgeAll(t, e.s) // an empty store has nothing to purge
	ids := e.writeN(20)
	for _, id := range ids {
		e.index(1, store.IndexEntry{RequestID: id, HeadText: fmt.Sprintf("needle %d.", id)})
	}
	if _, err := e.s.DeleteRequests(e.ctx(), ids[5:]); err != nil {
		t.Fatal(err)
	}
	PurgeAll(t, e.s)
	want := slices.Clone(ids[:5])
	slices.Reverse(want)
	if got := e.ids(e.list(store.RequestFilter{Limit: 100, Search: "needle"})); !slices.Equal(got, want) {
		t.Errorf("search after purging = %v, want %v", got, want)
	}
	for _, id := range ids {
		n := 0
		if id <= ids[4] {
			n = 1
		}
		if got := e.list(store.RequestFilter{Limit: 100, Search: fmt.Sprintf("needle %d.", id)}); len(got) != n {
			t.Errorf("search for request %d found %d, want %d", id, len(got), n)
		}
	}
	// Everything gone, then used again.
	if _, err := e.s.DeleteRequests(e.ctx(), ids); err != nil {
		t.Fatal(err)
	}
	PurgeAll(t, e.s)
	next := e.write(store.Batch{Requests: []store.Request{Req(e.start(e.groups()[0].ID), e.clock.Now(), 1)}})
	e.index(1, store.IndexEntry{RequestID: next[0], HeadText: "needle"})
	if got := e.ids(e.list(store.RequestFilter{Limit: 100, Search: "needle"})); !slices.Equal(got, next) {
		t.Errorf("search in a store that was empty = %v, want %v", got, next)
	}
}

// testConcurrentDeletes writes, indexes, deletes and purges at the same
// time. Afterwards, what is left must fit together.
func testConcurrentDeletes(e *env) {
	t := e.t
	g := e.createLimit("/a", store.MaxLimit)
	w := e.start(g.ID)
	ctx, cancel := context.WithCancel(e.ctx())
	defer cancel()
	const batches, size = 40, 10
	var (
		work, background sync.WaitGroup
		deleted          int64
		errs             = make(chan error, 8)
	)
	report := func(what string, err error) {
		if err != nil && ctx.Err() == nil {
			select {
			case errs <- fmt.Errorf("%s: %w", what, err):
			default:
			}
		}
	}
	written := make(chan []int64, batches)
	work.Go(func() {
		defer close(written)
		for b := range batches {
			var reqs []store.Request
			for i := range size {
				reqs = append(reqs, Req(w, e.clock.Now(), b*size+i))
			}
			ids, err := e.s.WriteBatch(ctx, store.Batch{Requests: reqs})
			report("WriteBatch", err)
			written <- ids
		}
	})
	work.Go(func() {
		for ids := range written {
			// Half of them while the index may be writing them.
			n, err := e.s.DeleteRequests(ctx, ids[:size/2])
			report("DeleteRequests", err)
			deleted += n
		}
		n, err := e.s.EmptyGroup(ctx, g.ID+1000)
		if n != 0 || err == nil {
			report("EmptyGroup", fmt.Errorf("%d, %w", n, err))
		}
	})
	background.Go(func() {
		for ctx.Err() == nil {
			ids, err := e.s.IndexBacklog(ctx, 1, 0, 16)
			report("IndexBacklog", err)
			var entries []store.IndexEntry
			for _, id := range ids {
				entries = append(entries, store.IndexEntry{RequestID: id, Findings: []string{"seen"}, HeadText: "needle"})
			}
			report("WriteIndex", e.s.WriteIndex(ctx, 1, entries))
		}
	})
	background.Go(func() {
		for ctx.Err() == nil {
			_, err := e.s.Purge(ctx)
			report("Purge", err)
		}
	})
	work.Wait()
	cancel()
	background.Wait()
	select {
	case err := <-errs:
		t.Fatal(err)
	default:
	}

	const want = batches * size / 2
	if deleted != want {
		t.Errorf("deleted %d, want %d", deleted, want)
	}
	for ids := e.backlog(1, 0); len(ids) > 0; ids = e.backlog(1, 0) {
		for _, id := range ids {
			e.index(1, store.IndexEntry{RequestID: id, Findings: []string{"seen"}, HeadText: "needle"})
		}
	}
	PurgeAll(t, e.s)
	all := e.ids(e.list(store.RequestFilter{Limit: store.MaxListRequests}))
	if len(all) != want {
		t.Errorf("%d requests left, want %d", len(all), want)
	}
	for what, f := range map[string]store.RequestFilter{"search": {Search: "needle"}, "finding": {Finding: "seen"}} {
		f.Limit = store.MaxListRequests
		if got := e.ids(e.list(f)); !slices.Equal(got, all) {
			t.Errorf("%s finds %d requests, want the %d that are left", what, len(got), len(all))
		}
	}
	if got := e.window(w.ID).Captured; got != batches*size {
		t.Errorf("captured = %d, want %d", got, batches*size)
	}
}
