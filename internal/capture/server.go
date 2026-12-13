// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/httpx"
	"github.com/Koebes26/skopos/internal/store"
)

// Options configure the capture role.
type Options struct {
	// MaxHeaderBytes, ReadHeaderTimeout, ReadTimeout and WriteTimeout
	// bound each connection; there is no idle timeout, because no
	// connection is kept alive.
	MaxHeaderBytes    int
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	// HeaderSlack is what net/http reads beyond MaxHeaderBytes.
	HeaderSlack     int
	MaxBodyBytes    int64
	MaxReadBytes    int64
	MaxConnections  int
	QueueSize       int
	QueueMaxBytes   int64
	MaxStorageBytes int64
	// Now is for tests; nil means time.Now.
	Now func() time.Time
	// FlushInterval is for tests; 0 means the default of the recorder.
	FlushInterval time.Duration
	// Written, if set, runs after every batch the store took; see
	// RecorderOptions.
	Written func(stored, counted bool)
}

// Server is the capture role: an HTTP server that keeps no connection
// alive, the connection limit, and the recorder that writes to the store.
type Server struct {
	HTTP   *http.Server
	router *group.Router
	rec    *Recorder
	drops  *Drops
	usage  *Usage
	limits connLimits
	slots  chan struct{}
	reject func(*Conn)
	now    func() time.Time
}

// NewServer builds the capture role on st. router decides about each
// request. Run must be called to start the writer, Close to flush it.
func NewServer(ctx context.Context, st store.Store, router *group.Router, opts Options, logger *slog.Logger) (*Server, error) {
	if opts.MaxConnections <= 0 || opts.MaxReadBytes < opts.MaxBodyBytes || opts.MaxStorageBytes <= 0 {
		return nil, errors.New("capture: connection, read and storage limits must be set")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	drops := NewDrops(now)
	usage := NewUsage(opts.MaxStorageBytes)
	rec, err := NewRecorder(ctx, st, usage, drops, RecorderOptions{
		QueueSize: opts.QueueSize, QueueMaxBytes: opts.QueueMaxBytes, FlushInterval: opts.FlushInterval,
		Written: opts.Written,
	}, logger)
	if err != nil {
		return nil, err
	}
	h := &handler{router: router, rec: rec, usage: usage, drops: drops, maxBody: opts.MaxBodyBytes, maxRead: opts.MaxReadBytes, now: now}
	srv := httpx.NewServer(h, httpx.Limits{
		MaxHeaderBytes:    opts.MaxHeaderBytes,
		ReadHeaderTimeout: opts.ReadHeaderTimeout,
		ReadTimeout:       opts.ReadTimeout,
		WriteTimeout:      opts.WriteTimeout,
		// Unused: no connection is kept alive.
		IdleTimeout: opts.ReadHeaderTimeout,
	}, logger, "capture")
	// One request per connection: the bytes on a connection belong to
	// exactly one request, and every response closes the connection the
	// same way, whether the body was read or not.
	srv.SetKeepAlivesEnabled(false)
	srv.ConnContext = connContext
	return &Server{
		HTTP: srv, router: router, rec: rec, drops: drops, usage: usage,
		limits: connLimits{head: opts.MaxHeaderBytes + opts.HeaderSlack, body: opts.MaxBodyBytes},
		slots:  make(chan struct{}, opts.MaxConnections), reject: h.recordRejected, now: now,
	}, nil
}

// Listener wraps ln with the connection limit and the recording of bytes.
// The server must serve on the wrapped listener.
func (s *Server) Listener(ln net.Listener) net.Listener {
	return &listener{Listener: ln, slots: s.slots, limits: s.limits, drops: s.drops, reject: s.reject, now: s.now}
}

// Run writes captured requests to the store until Close.
func (s *Server) Run(ctx context.Context) {
	s.rec.Run(ctx)
}

// Close writes what is queued. Call it after the HTTP server has shut down.
func (s *Server) Close(ctx context.Context) error {
	return s.rec.Close(ctx)
}

// Changed brings the capture role up to date after groups changed, as the
// callback of group.Service: the router reloads the groups, and the sum of
// stored bytes is taken again, because a deleted group took its requests
// with it.
func (s *Server) Changed(ctx context.Context) error {
	if err := s.router.Reload(ctx); err != nil {
		return err
	}
	if err := s.rec.Resync(ctx); err != nil {
		return fmt.Errorf("capture: %w", err)
	}
	return nil
}

// Usage returns the stored bytes and those reserved by requests on their
// way to the store.
func (s *Server) Usage() (stored, pending int64) {
	return s.usage.Used()
}
