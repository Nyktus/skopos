// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/store"
)

// waitStored waits until the store holds n requests and returns their IDs.
func (e *env) waitStored(n int) []int64 {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		list, err := e.st.Requests(e.t.Context(), store.RequestFilter{Limit: store.MaxListRequests})
		if err != nil {
			e.t.Fatal(err)
		}
		if len(list) == n {
			ids := make([]int64, n)
			for i, r := range list {
				ids[i] = r.ID
			}
			return ids
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("%d stored, want %d", len(list), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestDeletingMakesRoomInTheStorage: full, then deleted, then the next
// request is recorded, for every way to delete.
func TestDeletingMakesRoomInTheStorage(t *testing.T) {
	const head = "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 50\r\n\r\n"
	const size = int64(len(head) + 50)
	req := head + strings.Repeat("z", 50)
	for what, del := range map[string]func(*env, int64, []int64) (int64, error){
		"requests": func(e *env, _ int64, ids []int64) (int64, error) { return e.svc.DeleteRequests(t.Context(), ids) },
		"empty":    func(e *env, g int64, _ []int64) (int64, error) { return e.svc.Empty(t.Context(), g) },
	} {
		t.Run(what, func(t *testing.T) {
			e := newEnv(t, withOptions(func(o *capture.Options) { o.MaxStorageBytes = size + store.MaxTrailingBytes }))
			g := e.group("/", 25, 200, "")
			if code := status(e.send(req)); code != http.StatusOK {
				t.Fatalf("first: %d", code)
			}
			if got := e.send(req); got != notFound {
				t.Fatalf("beyond the limit: %q", got)
			}
			ids := e.waitStored(1)
			if n, err := del(e, g.ID, ids); err != nil || n != 1 {
				t.Fatalf("deleted %d, %v", n, err)
			}
			if stored, pending := e.srv.Usage(); stored != 0 || pending != 0 {
				t.Errorf("usage after deleting = %d + %d", stored, pending)
			}
			if code := status(e.send(req)); code != http.StatusOK {
				t.Errorf("after deleting: %d", code)
			}
			e.waitStored(1)
			gs, err := e.st.Groups(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if gs[0].Window == nil || gs[0].Window.Captured != 2 {
				t.Errorf("window = %+v, want both requests counted", gs[0].Window)
			}
		})
	}
}

// TestDeletingMakesNoRoomInTheWindow: a full window stays full, so that
// deleting never makes a group record again on its own.
func TestDeletingMakesNoRoomInTheWindow(t *testing.T) {
	e := newEnv(t)
	g := e.group("/", 2, 200, "")
	const req = "GET / HTTP/1.1\r\nHost: a\r\n\r\n"
	for range 2 {
		if code := status(e.send(req)); code != http.StatusOK {
			t.Fatal(code)
		}
	}
	e.waitStored(2)
	if n, err := e.svc.Empty(t.Context(), g.ID); err != nil || n != 2 {
		t.Fatalf("Empty = %d, %v", n, err)
	}
	if got := e.send(req); got != notFound {
		t.Errorf("a full window took a request after its requests were deleted: %q", got)
	}
	if d := e.drops(); d[dropKey{store.DropLimitReached, g.ID}] != 1 {
		t.Errorf("drops %v", d)
	}
}

// TestUsageFitsTheStoreAfterConcurrentDeletes: requests arrive, reach the
// store and are deleted at the same time; afterwards, the bytes the capture
// role counts are those the store holds.
func TestUsageFitsTheStoreAfterConcurrentDeletes(t *testing.T) {
	e := newEnv(t, withOptions(func(o *capture.Options) { o.FlushInterval = time.Millisecond }))
	g := e.group("/", store.MaxLimit, 200, "")
	var senders, deleter sync.WaitGroup
	for range 4 {
		senders.Go(func() {
			for range 60 {
				e.send("POST /x HTTP/1.1\r\nHost: a\r\nContent-Length: 5\r\n\r\nhello")
			}
		})
	}
	var sent atomic.Bool
	deleter.Go(func() {
		for i := 0; !sent.Load(); i++ {
			if i%5 == 0 {
				if _, err := e.svc.Empty(t.Context(), g.ID); err != nil {
					t.Error(err)
				}
				continue
			}
			list, err := e.st.Requests(t.Context(), store.RequestFilter{Limit: 3})
			if err != nil {
				t.Error(err)
			}
			for _, r := range list {
				if _, err := e.svc.DeleteRequests(t.Context(), []int64{r.ID}); err != nil {
					t.Error(err)
				}
			}
		}
	})
	senders.Wait()
	sent.Store(true)
	deleter.Wait()
	e.stop()
	want, err := e.st.StoredBytes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stored, pending := e.srv.Usage(); stored != want || pending != 0 {
		t.Errorf("usage = %d + %d, the store holds %d", stored, pending, want)
	}
}

// brokenGroups fails to list the groups once broken.
type brokenGroups struct {
	store.Store
	broken atomic.Bool
}

func (s *brokenGroups) Groups(ctx context.Context) ([]store.Group, error) {
	if s.broken.Load() {
		return nil, errors.New("disk error")
	}
	return s.Store.Groups(ctx)
}

// TestChangedSumsAlthoughTheGroupsFail: the two things Changed does do not
// depend on each other.
func TestChangedSumsAlthoughTheGroupsFail(t *testing.T) {
	var st *brokenGroups
	e := newEnv(t, withStore(func(s store.Store) store.Store { st = &brokenGroups{Store: s}; return st }))
	e.group("/", 5, 200, "")
	e.send("GET / HTTP/1.1\r\nHost: a\r\n\r\n")
	ids := e.waitStored(1)
	st.broken.Store(true)
	if n, err := e.svc.DeleteRequests(t.Context(), ids); n != 1 || err == nil {
		t.Errorf("DeleteRequests = %d, %v, want the failed reload reported", n, err)
	}
	if stored, _ := e.srv.Usage(); stored != 0 {
		t.Errorf("%d bytes counted after everything was deleted", stored)
	}
}
