// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/sqlite"
	"github.com/Koebes26/skopos/internal/tlsca"
)

// env runs the capture role on a real listener and a real store, because
// what matters is what goes over the wire and what reaches the store.
type env struct {
	t      *testing.T
	st     store.Store
	srv    *capture.Server
	svc    *group.Service
	addr   string
	once   sync.Once
	served sync.WaitGroup
	ran    chan struct{}
	// tlsAddr is the address of the HTTPS listener, roots trust its CA;
	// both are only set with withTLS.
	tlsAddr string
	roots   *x509.CertPool
}

func defaultOptions() capture.Options {
	return capture.Options{
		MaxHeaderBytes:    8 << 10,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       2 * time.Second,
		WriteTimeout:      2 * time.Second,
		HeaderSlack:       4 << 10,
		MaxBodyBytes:      1 << 20,
		MaxReadBytes:      4 << 20,
		MaxConnections:    64,
		QueueSize:         100,
		QueueMaxBytes:     64 << 20,
		MaxStorageBytes:   1 << 30,
		FlushInterval:     5 * time.Millisecond,
	}
}

type envOption func(*capture.Options, *store.Store)

func withOptions(f func(*capture.Options)) envOption {
	return func(o *capture.Options, _ *store.Store) { f(o) }
}

func withStore(wrap func(store.Store) store.Store) envOption {
	return func(_ *capture.Options, s *store.Store) { *s = wrap(*s) }
}

// withTLS adds the HTTPS listener with a new CA, accepting TLS from
// minVersion on.
func withTLS(minVersion uint16) envOption {
	return func(o *capture.Options, _ *store.Store) {
		o.TLS = &capture.TLSOptions{MinVersion: minVersion}
	}
}

func newEnv(t *testing.T, opts ...envOption) *env {
	t.Helper()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, sqlite.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	o := defaultOptions()
	var st store.Store = db
	for _, f := range opts {
		f(&o, &st)
	}
	router, err := group.NewRouter(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	var roots *x509.CertPool
	if o.TLS != nil {
		ca, err := tlsca.Load(ctx, t.TempDir(), time.Now(), slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		iss, err := tlsca.NewIssuer(ca, nil)
		if err != nil {
			t.Fatal(err)
		}
		o.TLS.GetCertificate = iss.GetCertificate
		roots = x509.NewCertPool()
		roots.AddCert(ca.Certificate())
	}
	srv, err := capture.NewServer(ctx, st, router, o, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ln := listen(t)
	e := &env{
		t: t, st: st, srv: srv, svc: group.NewService(st, srv.Changed), addr: ln.Addr().String(),
		ran: make(chan struct{}), roots: roots,
	}
	go func() {
		defer close(e.ran)
		srv.Run(context.WithoutCancel(ctx))
	}()
	e.serve(srv.Listener(ln))
	if o.TLS != nil {
		tln := listen(t)
		e.tlsAddr = tln.Addr().String()
		wrapped, err := srv.TLSListener(tln)
		if err != nil {
			t.Fatal(err)
		}
		e.serve(wrapped)
	}
	t.Cleanup(e.stop)
	return e
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func (e *env) serve(ln net.Listener) {
	e.served.Add(1)
	go func() {
		defer e.served.Done()
		_ = e.srv.HTTP.Serve(ln)
	}()
}

// dialTLS opens a TLS connection to the HTTPS listener with cfg, which
// trusts the CA of the listener unless it says otherwise.
func (e *env) dialTLS(cfg *tls.Config) (*tls.Conn, error) {
	e.t.Helper()
	if cfg.RootCAs == nil {
		cfg.RootCAs = e.roots
	}
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 2 * time.Second}, Config: cfg}
	c, err := d.DialContext(e.t.Context(), "tcp", e.tlsAddr)
	if err != nil {
		return nil, err
	}
	tc := c.(*tls.Conn) //nolint:forcetypeassert // tls.Dialer returns *tls.Conn
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	return tc, nil
}

// sendTLS sends raw bytes over TLS with cfg and returns the answer, with
// the Date header removed.
func (e *env) sendTLS(cfg *tls.Config, raw string) string {
	e.t.Helper()
	c, err := e.dialTLS(cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := io.WriteString(c, raw); err != nil {
		e.t.Fatal(err)
	}
	resp, err := io.ReadAll(c)
	if err != nil && !isReset(err) {
		e.t.Fatalf("read: %v", err)
	}
	return withoutDate(string(resp))
}

// stop shuts the server down and writes what is queued, so that the store
// holds everything that was recorded.
func (e *env) stop() {
	e.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := e.srv.HTTP.Shutdown(ctx); err != nil {
			_ = e.srv.HTTP.Close()
		}
		e.served.Wait()
		if err := e.srv.Close(ctx); err != nil {
			e.t.Errorf("close: %v", err)
		}
		<-e.ran
	})
}

// closeConnections shuts the HTTP server down and waits until every
// connection is closed, without waiting for the writer.
func (e *env) closeConnections() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := e.srv.HTTP.Shutdown(ctx); err != nil {
		e.t.Errorf("shutdown: %v", err)
	}
}

// group creates and starts a group answering with status and body.
func (e *env) group(prefix string, limit, status int, body string) store.Group {
	e.t.Helper()
	g, err := e.svc.Create(e.t.Context(), store.GroupSpec{
		PathPrefix: prefix, Limit: limit,
		Response: store.Response{Responder: store.ResponderStatic, Status: status, Body: []byte(body)},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.Start(e.t.Context(), g.ID); err != nil {
		e.t.Fatal(err)
	}
	return g
}

// requests stops the server and returns every stored request, oldest first.
func (e *env) requests() []store.Request {
	e.t.Helper()
	e.stop()
	list, err := e.st.Requests(e.t.Context(), store.RequestFilter{Limit: store.MaxListRequests})
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]store.Request, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		r, err := e.st.Request(e.t.Context(), list[i].ID)
		if err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

type dropKey struct {
	reason store.DropReason
	group  int64
}

// drops stops the server and returns the counts of requests not recorded.
func (e *env) drops() map[dropKey]int64 {
	e.t.Helper()
	e.stop()
	list, err := e.st.Drops(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	m := map[dropKey]int64{}
	for _, d := range list {
		m[dropKey{d.Reason, d.GroupID}] = d.Count
	}
	return m
}

func (e *env) dial() net.Conn {
	e.t.Helper()
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(e.t.Context(), "tcp", e.addr)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		e.t.Fatal(err)
	}
	return conn
}

// send writes raw bytes and returns everything the server sends until it
// closes the connection, with the Date header removed. Every response
// closes the connection; a timeout here means it did not.
func (e *env) send(raw string) string {
	e.t.Helper()
	conn := e.dial()
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, raw); err != nil {
		e.t.Fatal(err)
	}
	resp, err := io.ReadAll(conn)
	if err != nil && !isReset(err) {
		e.t.Fatalf("read: %v", err)
	}
	return withoutDate(string(resp))
}

// isReset reports a connection that the server closed with unread bytes,
// which the kernel turns into a reset.
func isReset(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && strings.Contains(op.Err.Error(), "reset")
}

func withoutDate(resp string) string {
	var out []string
	for line := range strings.SplitSeq(resp, "\r\n") {
		if !strings.HasPrefix(line, "Date: ") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\r\n")
}

func status(resp string) int {
	var code int
	if len(resp) >= 12 {
		for _, c := range resp[9:12] {
			code = code*10 + int(c-'0')
		}
	}
	return code
}

const notFound = "HTTP/1.1 404 Not Found\r\nContent-Length: 19\r\nContent-Type: text/plain; charset=utf-8\r\nX-Content-Type-Options: nosniff\r\nConnection: close\r\n\r\n404 page not found\n"

// blockingStore holds every WriteBatch until release is closed.
type blockingStore struct {
	store.Store
	entered chan struct{}
	release chan struct{}
}

func (s *blockingStore) WriteBatch(ctx context.Context, b store.Batch) ([]int64, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-s.release
	return s.Store.WriteBatch(ctx, b)
}
