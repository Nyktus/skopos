// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package events

import (
	"errors"
	"net/http"
	"strconv"
	"time"
)

// Defaults of a stream.
const (
	// DefaultMaxStreams bounds the open streams of an instance. The UI
	// keeps one per visible tab.
	DefaultMaxStreams = 32
	// DefaultInterval is the shortest time between two events of a
	// stream. Every event makes the UI load again, so a busy capture
	// listener must not turn into a flood of reads.
	DefaultInterval = time.Second
	// DefaultHeartbeat keeps proxies from closing a quiet stream and lets
	// the server notice a client that went away.
	DefaultHeartbeat = 25 * time.Second
	// DefaultWriteTimeout bounds every write, so that a client that stops
	// reading cannot hold a stream open.
	DefaultWriteTimeout = 10 * time.Second
	// retryMillis tells EventSource how long to wait before it connects
	// again after the connection broke.
	retryMillis = 5000
	// RetryAfter is what a client that is refused waits before it tries
	// again.
	RetryAfter = 60 * time.Second
)

// StreamOptions configure the handler of the stream. Zero values take the
// defaults; tests shorten the times.
type StreamOptions struct {
	Interval     time.Duration
	Heartbeat    time.Duration
	WriteTimeout time.Duration
}

// tooMany is the error of a refused stream, in the form of the API.
const tooMany = `{"error":{"code":"too_many_streams","message":"too many live update streams are open"}}` + "\n"

// Handler returns the handler of GET /api/events: a stream of Server-Sent
// Events, each named "change" with the kinds that changed as its data. A
// stream sends no ID: the events carry no data that could be missed, and
// the UI loads everything again whenever it connects.
func (h *Hub) Handler(opts StreamOptions) http.Handler {
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.Heartbeat <= 0 {
		opts.Heartbeat = DefaultHeartbeat
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = DefaultWriteTimeout
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.serve(w, r, opts)
	})
}

func (h *Hub) serve(w http.ResponseWriter, r *http.Request, opts StreamOptions) {
	s := h.subscribe()
	if s == nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", strconv.Itoa(int(RetryAfter/time.Second)))
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(tooMany))
		return
	}
	defer s.close()

	// The read deadline of the server needs no care: once the request is
	// read, net/http clears it for its read in the background. The write
	// deadline is moved with every write instead.
	rc := http.NewResponseController(w)
	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream")
	// Proxies such as nginx would otherwise hold events back.
	hd.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	write := func(text string) bool {
		if err := rc.SetWriteDeadline(time.Now().Add(opts.WriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := w.Write([]byte(text)); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !write("retry: " + strconv.Itoa(retryMillis) + "\n\n") {
		return
	}

	heartbeat := time.NewTicker(opts.Heartbeat)
	defer heartbeat.Stop()
	// held is set while changes wait for the interval to pass.
	var held <-chan time.Time
	var last time.Time
	send := func() bool {
		held = nil
		k := s.take()
		if k == 0 {
			return true
		}
		last = time.Now()
		heartbeat.Reset(opts.Heartbeat)
		return write("event: change\ndata: " + k.json() + "\n\n")
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.done:
			return
		case <-s.wake:
			if held != nil {
				continue
			}
			if wait := opts.Interval - time.Since(last); wait > 0 {
				held = time.After(wait)
				continue
			}
			if !send() {
				return
			}
		case <-held:
			if !send() {
				return
			}
		case <-heartbeat.C:
			if !write(":\n\n") {
				return
			}
		}
	}
}
