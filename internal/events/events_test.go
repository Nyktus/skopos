// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package events

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// testTimeout bounds every wait of a test, so that a broken stream fails
// the test instead of hanging it.
const testTimeout = 5 * time.Second

func newServer(t *testing.T, h *Hub, opts StreamOptions, setup func(*http.Server)) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h.Handler(opts))
	srv.Config.RegisterOnShutdown(h.Close)
	if setup != nil {
		setup(srv.Config)
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

// stream is the client side of an open stream. Lines arrive on a channel,
// so that every read can have a deadline.
type stream struct {
	res   *http.Response
	lines chan string
}

func open(ctx context.Context, t *testing.T, url string) *stream {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	s := &stream{res: res, lines: make(chan string, 64)}
	go func() {
		defer close(s.lines)
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			s.lines <- sc.Text()
		}
	}()
	return s
}

// next returns the next block of lines up to an empty line.
func (s *stream) next(t *testing.T, within time.Duration) []string {
	t.Helper()
	var block []string
	timer := time.NewTimer(within)
	defer timer.Stop()
	for {
		select {
		case l, ok := <-s.lines:
			if !ok {
				t.Fatalf("stream ended, block so far %q", block)
			}
			if l == "" {
				return block
			}
			block = append(block, l)
		case <-timer.C:
			t.Fatalf("no complete block within %v, so far %q", within, block)
		}
	}
}

// ended waits until the server closed the stream.
func (s *stream) ended(t *testing.T, within time.Duration) {
	t.Helper()
	timer := time.NewTimer(within)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-s.lines:
			if !ok {
				return
			}
		case <-timer.C:
			t.Fatalf("stream still open after %v", within)
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStreamSendsKindsOnly(t *testing.T) {
	h := NewHub(4)
	srv := newServer(t, h, StreamOptions{Interval: time.Millisecond}, nil)
	s := open(t.Context(), t, srv.URL)
	if s.res.StatusCode != http.StatusOK || s.res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d, type %q", s.res.StatusCode, s.res.Header.Get("Content-Type"))
	}
	if got := s.next(t, testTimeout); len(got) != 1 || got[0] != "retry: 5000" {
		t.Fatalf("first block %q", got)
	}
	waitFor(t, "the stream to subscribe", func() bool { return h.Streams() == 1 })
	h.Publish(Status | Requests)
	if got := s.next(t, testTimeout); strings.Join(got, "|") != `event: change|data: ["requests","status"]` {
		t.Fatalf("event %q", got)
	}
	// Bits outside the known kinds are no change.
	h.Publish(Kind(0x80))
	select {
	case l := <-s.lines:
		t.Fatalf("event for an unknown kind: %q", l)
	case <-time.After(200 * time.Millisecond):
	}
	h.Publish(Groups)
	if got := s.next(t, testTimeout); strings.Join(got, "|") != `event: change|data: ["groups"]` {
		t.Fatalf("event %q", got)
	}
}

func TestStreamMergesChangesWithinTheInterval(t *testing.T) {
	h := NewHub(4)
	const interval = 300 * time.Millisecond
	srv := newServer(t, h, StreamOptions{Interval: interval}, nil)
	s := open(t.Context(), t, srv.URL)
	s.next(t, testTimeout)
	waitFor(t, "the stream to subscribe", func() bool { return h.Streams() == 1 })

	// The first change goes out at once.
	start := time.Now()
	h.Publish(Requests)
	s.next(t, testTimeout)
	if d := time.Since(start); d > interval/2 {
		t.Errorf("first event after %v, want at once", d)
	}
	// A burst within the interval becomes one event with every kind.
	for range 1000 {
		h.Publish(Requests)
	}
	h.Publish(Status)
	h.Publish(Groups)
	got := s.next(t, testTimeout)
	if d := time.Since(start); d < interval {
		t.Errorf("second event after %v, want at least %v", d, interval)
	}
	if strings.Join(got, "|") != `event: change|data: ["requests","groups","status"]` {
		t.Fatalf("merged event %q", got)
	}
	// Nothing else is pending.
	select {
	case l := <-s.lines:
		t.Fatalf("unexpected line %q", l)
	case <-time.After(2 * interval):
	}
}

func TestStreamSendsHeartbeats(t *testing.T) {
	h := NewHub(4)
	srv := newServer(t, h, StreamOptions{Heartbeat: 50 * time.Millisecond}, nil)
	s := open(t.Context(), t, srv.URL)
	s.next(t, testTimeout)
	for range 3 {
		if got := s.next(t, time.Second); len(got) != 1 || got[0] != ":" {
			t.Fatalf("heartbeat %q", got)
		}
	}
}

func TestStreamLimit(t *testing.T) {
	h := NewHub(1)
	srv := newServer(t, h, StreamOptions{}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	first := open(ctx, t, srv.URL)
	first.next(t, testTimeout)

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") != "60" ||
		res.Header.Get("Content-Type") != "application/json" || !strings.Contains(string(body), `"too_many_streams"`) {
		t.Fatalf("over the limit: %d %v %s", res.StatusCode, res.Header, body)
	}

	// A closed stream frees its place.
	cancel()
	waitFor(t, "the stream to close", func() bool { return h.Streams() == 0 })
	again := open(t.Context(), t, srv.URL)
	if again.res.StatusCode != http.StatusOK {
		t.Fatalf("after the first closed: %d", again.res.StatusCode)
	}
}

func TestStreamEndsWhenTheClientGoes(t *testing.T) {
	h := NewHub(4)
	srv := newServer(t, h, StreamOptions{}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	s := open(ctx, t, srv.URL)
	s.next(t, testTimeout)
	waitFor(t, "the stream to subscribe", func() bool { return h.Streams() == 1 })
	cancel()
	waitFor(t, "the stream to end", func() bool { return h.Streams() == 0 })
}

func TestShutdownEndsStreams(t *testing.T) {
	h := NewHub(4)
	srv := newServer(t, h, StreamOptions{}, nil)
	s := open(t.Context(), t, srv.URL)
	s.next(t, testTimeout)
	waitFor(t, "the stream to subscribe", func() bool { return h.Streams() == 1 })

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	start := time.Now()
	if err := srv.Config.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("shutdown took %v", d)
	}
	s.ended(t, testTimeout)

	// A closed hub refuses new streams.
	rec := httptest.NewRecorder()
	h.Handler(StreamOptions{}).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/events", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("after close: %d", rec.Code)
	}
}

// The timeouts of the UI server are shorter than a stream lives. net/http
// clears the read deadline for its read in the background; the stream moves
// the write deadline with every write.
func TestStreamOutlivesServerTimeouts(t *testing.T) {
	h := NewHub(4)
	const timeout = 200 * time.Millisecond
	srv := newServer(t, h, StreamOptions{Interval: time.Millisecond, Heartbeat: time.Hour}, func(s *http.Server) {
		s.ReadTimeout = timeout
		s.WriteTimeout = timeout
	})
	s := open(t.Context(), t, srv.URL)
	s.next(t, testTimeout)
	time.Sleep(3 * timeout)
	h.Publish(Groups)
	if got := s.next(t, testTimeout); strings.Join(got, "|") != `event: change|data: ["groups"]` {
		t.Fatalf("event after the server timeouts %q", got)
	}
	if h.Streams() != 1 {
		t.Errorf("streams = %d", h.Streams())
	}
}

// stuckWriter accepts the head of the stream and then blocks every write
// until its write deadline, like a client that stopped reading.
type stuckWriter struct {
	header http.Header
	mu     sync.Mutex
	dl     time.Time
	writes int
}

func (w *stuckWriter) Header() http.Header { return w.header }
func (w *stuckWriter) WriteHeader(int)     {}
func (w *stuckWriter) FlushError() error   { return nil }

func (w *stuckWriter) SetWriteDeadline(t time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dl = t
	return nil
}

func (w *stuckWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes++
	first := w.writes == 1
	w.mu.Unlock()
	if first {
		return len(p), nil
	}
	for {
		w.mu.Lock()
		dl := w.dl
		w.mu.Unlock()
		if !dl.IsZero() && time.Now().After(dl) {
			return 0, errors.New("write deadline exceeded")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestStreamGivesUpOnAClientThatStopsReading(t *testing.T) {
	h := NewHub(4)
	w := &stuckWriter{header: http.Header{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Handler(StreamOptions{Interval: time.Millisecond, WriteTimeout: 50 * time.Millisecond}).
			ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/events", nil))
	}()
	waitFor(t, "the stream to subscribe", func() bool { return h.Streams() == 1 })
	h.Publish(Requests)
	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("the stream kept waiting for a client that does not read")
	}
	if h.Streams() != 0 {
		t.Errorf("streams = %d", h.Streams())
	}
}

func TestPublishNeverBlocks(t *testing.T) {
	h := NewHub(4)
	s := h.subscribe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100000 {
			h.Publish(Requests)
		}
		h.Publish(Status)
	}()
	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("Publish blocked on a stream that does not read")
	}
	if k := s.take(); k != Requests|Status {
		t.Errorf("pending = %b", k)
	}
	if k := s.take(); k != 0 {
		t.Errorf("pending after take = %b", k)
	}
	s.close()
	h.Publish(Groups)
	if h.Streams() != 0 {
		t.Errorf("streams = %d", h.Streams())
	}
}
