// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Koebes26/skopos/internal/forwarded"
	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/httpx"
	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/tlsca"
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
	// TLS configures the HTTPS listener; nil means there is none.
	TLS *TLSOptions
	// Proxies are the trusted proxies, whose reports about the client are
	// recorded with a request; none by default.
	Proxies forwarded.Trust
}

// TLSOptions configure the HTTPS listener.
type TLSOptions struct {
	// GetCertificate returns the certificate for a client, as
	// tls.Config.GetCertificate.
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	// MinVersion is the oldest version of TLS accepted, down to TLS 1.0.
	MinVersion uint16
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
	tls    *tls.Config
	// handshake bounds what a TLS handshake writes.
	handshake time.Duration
	// ja4 is the setting of the same name: whether the fingerprint of a
	// ClientHello is computed. A handshake reads it once; a change applies
	// to the connections that start their handshake after it.
	ja4 *atomic.Bool
	st  store.Store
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
	settings, err := st.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("capture: read the settings: %w", err)
	}
	fingerprint := new(atomic.Bool)
	fingerprint.Store(settings.JA4)
	trust := opts.Proxies
	h := &handler{trust: &trust, router: router, rec: rec, usage: usage, drops: drops, maxBody: opts.MaxBodyBytes, maxRead: opts.MaxReadBytes, now: now}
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
		tls: tlsConfig(opts.TLS, fingerprint), handshake: opts.ReadHeaderTimeout, ja4: fingerprint, st: st,
	}, nil
}

// tlsConfig builds the configuration of the HTTPS listener, nil without
// one.
//
//   - Every cipher suite of crypto/tls is accepted, down to the minimum
//     version, so that old clients get as far as their request.
//   - No application protocol is negotiated: the listener speaks HTTP/1.1
//     only, and a client that offers only h2 is not turned away by an
//     alert. What it offered is recorded.
//   - Without session tickets, every connection makes a full handshake,
//     so that every ClientHello shows what the client offers.
//   - While fingerprint is set, the JA4 fingerprint of the first
//     ClientHello is computed, before crypto/tls picks a version, but only
//     what a request is recorded with is kept.
func tlsConfig(o *TLSOptions, fingerprint *atomic.Bool) *tls.Config {
	if o == nil {
		return nil
	}
	return &tls.Config{
		MinVersion:             o.MinVersion,
		MaxVersion:             tls.VersionTLS13,
		CipherSuites:           tlsca.CipherSuites(),
		SessionTicketsDisabled: true,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if rc, ok := hello.Conn.(*rawConn); ok && fingerprint.Load() {
				rc.owner.noteFingerprint(hello)
			}
			// nil keeps this configuration.
			return nil, nil
		},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if rc, ok := hello.Conn.(*rawConn); ok {
				rc.owner.noteHello(hello)
			}
			return o.GetCertificate(hello)
		},
	}
}

// Listener wraps ln with the connection limit and the recording of bytes,
// as the HTTP listener. The server must serve on the wrapped listener.
func (s *Server) Listener(ln net.Listener) net.Listener {
	return &listener{Listener: ln, slots: s.slots, limits: s.limits, drops: s.drops, reject: s.reject, now: s.now}
}

// TLSListener wraps ln like Listener, as the HTTPS listener: every
// connection is TLS. It needs Options.TLS.
func (s *Server) TLSListener(ln net.Listener) (net.Listener, error) {
	if s.tls == nil {
		return nil, errors.New("capture: the HTTPS listener needs TLS options")
	}
	return &listener{
		Listener: ln, slots: s.slots, limits: s.limits, drops: s.drops, reject: s.reject, now: s.now,
		tls: s.tls, handshake: s.handshake,
	}, nil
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
// stored bytes is taken again, because requests may have been deleted. One
// failing does not keep the other from being done: without a fresh sum,
// storage would stay full although there is room.
func (s *Server) Changed(ctx context.Context) error {
	rerr := s.router.Reload(ctx)
	if err := s.rec.Resync(ctx); err != nil {
		return errors.Join(rerr, fmt.Errorf("capture: %w", err))
	}
	return rerr
}

// SettingsChanged brings the capture role up to date after the settings
// changed: it reads them from the store.
func (s *Server) SettingsChanged(ctx context.Context) error {
	settings, err := s.st.Settings(ctx)
	if err != nil {
		return fmt.Errorf("capture: read the settings: %w", err)
	}
	s.ja4.Store(settings.JA4)
	return nil
}

// Usage returns the stored bytes and those reserved by requests on their
// way to the store.
func (s *Server) Usage() (stored, pending int64) {
	return s.usage.Used()
}
