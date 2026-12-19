// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package app wires the roles of Skopos into listeners and runs them until
// the context ends.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/Koebes26/skopos/internal/api"
	"github.com/Koebes26/skopos/internal/auth"
	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/config"
	"github.com/Koebes26/skopos/internal/events"
	"github.com/Koebes26/skopos/internal/forwarded"
	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/httpx"
	"github.com/Koebes26/skopos/internal/indexer"
	"github.com/Koebes26/skopos/internal/store/sqlite"
	"github.com/Koebes26/skopos/internal/tlsca"
	"github.com/Koebes26/skopos/internal/ui"
	"github.com/Koebes26/skopos/web"
)

// uiLimits bound the UI listener. It serves analysts, but in single-port
// mode and behind a proxy it is reachable from networks Skopos does not
// trust, so it gets limits like any other server.
var uiLimits = httpx.Limits{
	MaxHeaderBytes:    64 << 10,
	ReadHeaderTimeout: 10 * time.Second,
	ReadTimeout:       30 * time.Second,
	WriteTimeout:      60 * time.Second,
	IdleTimeout:       120 * time.Second,
}

// Listener names a listener of the process.
type Listener string

// The listeners of Skopos.
const (
	CaptureHTTP  Listener = "capture_http"
	CaptureHTTPS Listener = "capture_https"
	UI           Listener = "ui"
)

// Ready is called once per listener after it accepts connections. Tests use
// it to learn the port of a listener on ":0".
type Ready func(l Listener, addr net.Addr)

// listen opens a listener. Tests replace it to make a listener fail while
// it serves.
var listen = func(ctx context.Context, addr string) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", addr)
}

type listener struct {
	name   Listener
	addr   string
	server *http.Server
	ln     net.Listener
	// wrap, if set, wraps the listener before the server serves on it.
	wrap func(net.Listener) (net.Listener, error)
}

// Run opens the store, then a listener for each role in cfg, and serves until
// ctx ends or a listener fails. On the way out it stops accepting
// connections, lets running requests finish and writes what the capture role
// queued, all within cfg.ShutdownTimeout, and closes the store.
func Run(ctx context.Context, cfg *config.Config, logger *slog.Logger, ready Ready) (err error) {
	// The store comes first: a database that cannot be opened or migrated
	// stops the process before it accepts a single request.
	st, err := sqlite.Open(ctx, sqlite.Options{Dir: cfg.DataDir, Logger: logger})
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("store: close: %w", cerr))
		}
	}()
	logger.LogAttrs(ctx, slog.LevelInfo, "store opened", slog.String("dir", cfg.DataDir))

	var servers []listener
	// hub tells the web UI what changed. In this process, the capture
	// role feeds it after every batch and the group service after every
	// change.
	hub := events.NewHub(events.DefaultMaxStreams)
	// changed and settingsChanged tell the capture role of changes to the
	// groups and to the settings; nil without the role in this process.
	var changed, settingsChanged func(context.Context) error
	usage := func(ctx context.Context) (int64, *int64, error) {
		n, err := st.StoredBytes(ctx)
		return n, nil, err
	}
	// The analysis after writing serves the filters of the UI, so it runs
	// with the UI role. It stops before the store closes, because that was
	// deferred earlier.
	var idx *indexer.Indexer
	if cfg.Has(config.RoleUI) {
		idx = indexer.New(indexer.Options{
			Store: st, Version: api.IndexVersion, Derive: api.IndexEntryOf, Logger: logger,
			Indexed: func() { hub.Publish(events.Requests | events.Status) },
		})
		ictx, stopIndex := context.WithCancel(context.WithoutCancel(ctx))
		indexDone := make(chan struct{})
		go func() {
			defer close(indexDone)
			idx.Run(ictx)
		}()
		defer func() {
			stopIndex()
			<-indexDone
		}()
	}
	// flush writes what the capture role queued; nil without the role or
	// once it ran.
	var flush func(context.Context) error
	// On a return before serving, the queue is empty, but the writer still
	// has to stop before the store closes. This runs before the store
	// closes, because it was deferred later.
	defer func() {
		if flush != nil {
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
			defer cancel()
			err = errors.Join(err, flush(fctx))
		}
	}()
	if cfg.Has(config.RoleCapture) {
		router, rerr := group.NewRouter(ctx, st)
		if rerr != nil {
			return fmt.Errorf("capture: %w", rerr)
		}
		copts := captureOptions(cfg)
		if cfg.Capture.HTTPSAddr != "" {
			// The CA comes before any listener: a broken CA stops the
			// process before it accepts a single request.
			ca, err := tlsca.Load(ctx, cfg.DataDir, time.Now(), logger)
			if err != nil {
				return err
			}
			iss, err := tlsca.NewIssuer(ca, nil)
			if err != nil {
				return fmt.Errorf("tls: %w", err)
			}
			copts.TLS = &capture.TLSOptions{GetCertificate: iss.GetCertificate, MinVersion: cfg.Capture.TLSMinVersion}
		}
		copts.Written = func(stored, counted bool) {
			var k events.Kind
			if stored {
				k |= events.Requests | events.Status
			}
			if counted {
				k |= events.Status
			}
			hub.Publish(k)
			if stored && idx != nil {
				idx.Wake()
			}
		}
		capt, cerr := capture.NewServer(ctx, st, router, copts, logger)
		if cerr != nil {
			return cerr
		}
		changed, settingsChanged = capt.Changed, capt.SettingsChanged
		usage = func(context.Context) (int64, *int64, error) {
			stored, pending := capt.Usage()
			return stored, &pending, nil
		}
		// Both listeners share one server, and with it the groups, the
		// limits and the queue.
		if cfg.Capture.HTTPAddr != "" {
			servers = append(servers, listener{
				name: CaptureHTTP, addr: cfg.Capture.HTTPAddr, server: capt.HTTP,
				wrap: func(ln net.Listener) (net.Listener, error) { return capt.Listener(ln), nil },
			})
		}
		if cfg.Capture.HTTPSAddr != "" {
			servers = append(servers, listener{name: CaptureHTTPS, addr: cfg.Capture.HTTPSAddr, server: capt.HTTP, wrap: capt.TLSListener})
		}
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			capt.Run(ctx)
		}()
		flush = func(ctx context.Context) error {
			flush = nil
			if err := capt.Close(ctx); err != nil {
				return err
			}
			<-writerDone
			return nil
		}
	}
	if cfg.Has(config.RoleUI) {
		var captureProxies *forwarded.Trust
		if cfg.Has(config.RoleCapture) {
			captureProxies = &cfg.Proxies.Capture
		}
		// Every change of the groups is published, also one that the
		// capture role failed to take over: the store has it.
		// Any of them may have deleted requests, so the indexer looks
		// for what they left behind.
		publish := func(ctx context.Context) error {
			defer hub.Publish(events.Groups | events.Requests | events.Status)
			defer idx.Purge()
			if changed != nil {
				return changed(ctx)
			}
			return nil
		}
		opts := ui.Options{Hosts: cfg.UI.Hosts, API: api.Handler(api.Options{
			Store: st, Groups: group.NewService(st, publish), Usage: usage,
			StorageLimit: cfg.MaxStorageBytes, Logger: logger,
			Events: hub.Handler(events.StreamOptions{}), IndexPending: idx.Pending, SettingsChanged: settingsChanged,
			CaptureProxies: captureProxies, UIProxies: &cfg.Proxies.UI,
		}), Files: web.Dist()}
		if cfg.SignInRequired() {
			throttle := auth.NewThrottle(auth.DefaultBurst, auth.DefaultInterval, auth.DefaultMaxEntries, time.Now)
			opts.SignIn = auth.NewBasic(cfg.Admin.User, cfg.Admin.Password, throttle, &cfg.Proxies.UI, logger).Middleware
		}
		s := httpx.NewServer(ui.Handler(opts), uiLimits, logger, string(config.RoleUI))
		// Streams never become idle; Shutdown would wait for them until
		// its deadline.
		s.RegisterOnShutdown(hub.Close)
		servers = append(servers, listener{name: UI, addr: cfg.UI.Addr, server: s})
	}
	if len(servers) == 0 {
		return errors.New("no role to run")
	}

	if err := openAll(ctx, servers); err != nil {
		return err
	}

	errs := make(chan error, len(servers))
	for _, s := range servers {
		logger.LogAttrs(ctx, slog.LevelInfo, "listening",
			slog.String("listener", string(s.name)), slog.String("addr", s.ln.Addr().String()))
		if s.name == UI && !cfg.SignInRequired() {
			logger.LogAttrs(ctx, slog.LevelWarn, "sign-in disabled; the web UI is reachable from this machine without a password",
				slog.String("addr", s.ln.Addr().String()))
		}
		go func() {
			if err := s.server.Serve(s.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs <- fmt.Errorf("%s listener: %w", s.name, err)
				return
			}
			errs <- nil
		}()
		if ready != nil {
			ready(s.name, s.ln.Addr())
		}
	}

	var runErrs []error
	running := len(servers)
	select {
	case <-ctx.Done():
		logger.LogAttrs(context.WithoutCancel(ctx), slog.LevelInfo, "shutting down")
	case err := <-errs:
		running--
		runErrs = append(runErrs, err)
		logger.LogAttrs(context.WithoutCancel(ctx), slog.LevelError, "listener failed, shutting down",
			slog.String("error", fmt.Sprint(err)))
	}
	// One deadline for finishing requests and writing the queue, so that
	// a stop takes no longer than the timeout an operator configured.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
	defer cancel()
	runErrs = append(runErrs, shutdown(sctx, servers))
	// Shutdown and Close make every Serve return. Wait for all of them, so
	// that no goroutine outlives Run and no second failure goes unreported.
	for range running {
		runErrs = append(runErrs, <-errs)
	}
	// The listeners are closed: nothing is queued any more.
	if flush != nil {
		runErrs = append(runErrs, flush(sctx))
	}
	return errors.Join(runErrs...)
}

func captureOptions(cfg *config.Config) capture.Options {
	return capture.Options{
		MaxHeaderBytes:    cfg.Capture.MaxHeaderBytes,
		ReadHeaderTimeout: cfg.Capture.ReadHeaderTimeout,
		ReadTimeout:       cfg.Capture.ReadTimeout,
		WriteTimeout:      cfg.Capture.WriteTimeout,
		HeaderSlack:       config.HeaderSlack,
		MaxBodyBytes:      cfg.Capture.MaxBodyBytes,
		MaxReadBytes:      cfg.Capture.MaxReadBytes,
		MaxConnections:    cfg.Capture.MaxConnections,
		QueueSize:         cfg.Queue.Size,
		QueueMaxBytes:     cfg.Queue.MaxBytes,
		MaxStorageBytes:   cfg.MaxStorageBytes,
		Proxies:           cfg.Proxies.Capture,
	}
}

func shutdown(ctx context.Context, servers []listener) error {
	var errs []error
	done := map[*http.Server]bool{}
	for _, s := range servers {
		// The listeners of the capture role share a server, which shuts
		// down once for both.
		if done[s.server] {
			continue
		}
		done[s.server] = true
		if err := s.server.Shutdown(ctx); err != nil {
			// The deadline passed with requests still running. Cut them
			// off instead of waiting for a client that may never finish.
			_ = s.server.Close()
			errs = append(errs, fmt.Errorf("%s listener: shutdown: %w", s.name, err))
		}
	}
	return errors.Join(errs...)
}

// openAll opens every listener before any serves, so that a port conflict
// stops the process before it accepts a single request. On a failure, it
// closes what it opened.
func openAll(ctx context.Context, servers []listener) error {
	for i := range servers {
		ln, err := listen(ctx, servers[i].addr)
		if err != nil {
			closeAll(servers)
			return fmt.Errorf("%s listener: %w", servers[i].name, err)
		}
		if servers[i].wrap != nil {
			wrapped, err := servers[i].wrap(ln)
			if err != nil {
				_ = ln.Close()
				closeAll(servers)
				return fmt.Errorf("%s listener: %w", servers[i].name, err)
			}
			ln = wrapped
		}
		servers[i].ln = ln
	}
	return nil
}

func closeAll(servers []listener) {
	for _, s := range servers {
		if s.ln != nil {
			_ = s.ln.Close()
		}
	}
}
