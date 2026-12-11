// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Command loadgen measures the capture role under load. It runs the capture
// role in its own process with a fresh database, sends requests from many
// connections for a while, and reports requests per second that were
// answered, stored and dropped, the size of the database and the memory
// used. Two baselines run a bare net/http server instead, with and without
// keep-alive, to show what one connection per request costs.
//
// Client and server share the machine, so the numbers are a lower bound of
// what the server alone can do. They are for comparing builds and settings
// on one machine, not for promises.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/config"
	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/sqlite"
)

type options struct {
	mode     string
	duration time.Duration
	conns    int
	body     int
	groups   int
	miss     float64
	last     bool
	dir      string
}

func main() {
	var o options
	flag.StringVar(&o.mode, "mode", "skopos", "skopos, baseline-keepalive or baseline-close")
	flag.DurationVar(&o.duration, "duration", 10*time.Second, "how long to send requests")
	flag.IntVar(&o.conns, "conns", 64, "concurrent connections")
	flag.IntVar(&o.body, "body", 512, "body bytes per request")
	flag.IntVar(&o.groups, "groups", 100, "running groups, each with the largest limit")
	flag.Float64Var(&o.miss, "miss", 0, "share of requests that match no group")
	flag.BoolVar(&o.last, "last", false, "send every request to the last group, the slowest to match")
	flag.StringVar(&o.dir, "dir", "", "data directory; a new temporary one if empty")
	flag.Parse()
	if err := run(o, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
}

type counts struct {
	ok, notFound, other, errs atomic.Int64
}

func run(o options, out io.Writer) error {
	if o.groups < 1 || o.groups > store.MaxGroups || o.conns < 1 || o.body < 0 {
		return errors.New("groups must be 1 to 200, conns at least 1, body not negative")
	}
	ctx := context.Background()
	var (
		addr     string
		stop     func() error
		report   func(*strings.Builder, float64) error
		keepOpen = o.mode == "baseline-keepalive"
	)
	switch o.mode {
	case "skopos":
		s, err := startSkopos(ctx, o)
		if err != nil {
			return err
		}
		addr, stop, report = s.addr, s.stop, s.report
	case "baseline-keepalive", "baseline-close":
		addr, stop = startBaseline(keepOpen)
		report = func(*strings.Builder, float64) error { return nil }
	default:
		return fmt.Errorf("unknown mode %q", o.mode)
	}

	var c counts
	var peak atomic.Uint64
	sampleDone := make(chan struct{})
	go sampleMemory(&peak, sampleDone)
	start := time.Now()
	deadline := start.Add(o.duration)
	var wg sync.WaitGroup
	var seed uint64
	for range o.conns {
		seed++
		wg.Go(func() { client(addr, o, keepOpen, deadline, seed, &c) })
	}
	wg.Wait()
	elapsed := time.Since(start)
	flushStart := time.Now()
	if err := stop(); err != nil {
		return err
	}
	flush := time.Since(flushStart)
	close(sampleDone)

	secs := elapsed.Seconds()
	var b strings.Builder
	fmt.Fprintf(&b, "mode %s, %s, %d connections, body %d bytes, %d groups, miss %.2f, last group %v\n",
		o.mode, o.duration, o.conns, o.body, o.groups, o.miss, o.last)
	fmt.Fprintf(&b, "machine: %s/%s, %d CPUs, GOMAXPROCS %d, %s\n",
		runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.GOMAXPROCS(0), runtime.Version())
	fmt.Fprintf(&b, "answered: %.0f/s (2xx %d, 404 %d, other %d, errors %d)\n",
		float64(c.ok.Load()+c.notFound.Load()+c.other.Load())/secs, c.ok.Load(), c.notFound.Load(), c.other.Load(), c.errs.Load())
	fmt.Fprintf(&b, "peak heap in use: %.1f MiB; writing the queue after the load took %s\n",
		float64(peak.Load())/(1<<20), flush.Round(time.Millisecond))
	fmt.Fprintf(&b, "2xx per second: %.0f\n", float64(c.ok.Load())/secs)
	if err := report(&b, secs); err != nil {
		return err
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func sampleMemory(peak *atomic.Uint64, done chan struct{}) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	var m runtime.MemStats
	for {
		runtime.ReadMemStats(&m)
		if m.HeapInuse > peak.Load() {
			peak.Store(m.HeapInuse)
		}
		select {
		case <-done:
			return
		case <-t.C:
		}
	}
}

// client sends requests until deadline: on a new connection each, or on one
// connection that stays open.
func client(addr string, o options, keepOpen bool, deadline time.Time, seed uint64, c *counts) {
	rnd := rand.New(rand.NewPCG(seed, 42)) //nolint:gosec // G404: picks paths for a load test
	body := strings.Repeat("b", o.body)
	var conn net.Conn
	var br *bufio.Reader
	defer func() {
		if conn != nil {
			_ = conn.Close()
		}
	}()
	d := net.Dialer{Timeout: 5 * time.Second}
	for time.Now().Before(deadline) {
		path := fmt.Sprintf("/g%d/x", rnd.IntN(o.groups))
		if o.last {
			path = fmt.Sprintf("/g%d/x", o.groups-1)
		}
		if rnd.Float64() < o.miss {
			path = "/miss/x"
		}
		if conn == nil {
			var err error
			conn, err = d.DialContext(context.Background(), "tcp", addr)
			if err != nil {
				c.errs.Add(1)
				continue
			}
			br = bufio.NewReader(conn)
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		req := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: load.test\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s", path, len(body), body)
		resp, err := writeAndRead(conn, br, req, keepOpen)
		if err != nil {
			c.errs.Add(1)
			_ = conn.Close()
			conn = nil
			continue
		}
		switch {
		case resp >= 200 && resp < 300:
			c.ok.Add(1)
		case resp == http.StatusNotFound:
			c.notFound.Add(1)
		default:
			c.other.Add(1)
		}
		if !keepOpen {
			closeNow(conn)
			conn = nil
		}
	}
}

// closeNow closes with a reset instead of the usual handshake. A load of one
// connection per request leaves tens of thousands of connections in
// TIME_WAIT otherwise, until no local port is free and the measurement
// shows the limits of loopback instead of the server.
func closeNow(conn net.Conn) {
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetLinger(0)
	}
	_ = conn.Close()
}

func writeAndRead(conn net.Conn, br *bufio.Reader, req string, keepOpen bool) (int, error) {
	if _, err := io.WriteString(conn, req); err != nil {
		return 0, err
	}
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return 0, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return 0, err
	}
	if keepOpen && resp.Close {
		return 0, errors.New("server closed a kept-alive connection")
	}
	return resp.StatusCode, nil
}

func startBaseline(keepAlive bool) (string, func() error) {
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusOK)
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	srv.SetKeepAlivesEnabled(keepAlive)
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	go func() { _ = srv.Serve(ln) }()
	return ln.Addr().String(), func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
}

type skopos struct {
	addr string
	dir  string
	temp bool
	st   *sqlite.Store
	srv  *capture.Server
	ran  chan struct{}
}

func startSkopos(ctx context.Context, o options) (*skopos, error) {
	dir, temp := o.dir, o.dir == ""
	if temp {
		var err error
		if dir, err = os.MkdirTemp("", "skopos-loadgen-*"); err != nil {
			return nil, err
		}
	}
	// The defaults of the configuration, as an operator gets them.
	cfg, err := config.Load(nil, nil)
	if err != nil {
		return nil, err
	}
	st, err := sqlite.Open(ctx, sqlite.Options{Dir: dir})
	if err != nil {
		return nil, err
	}
	for i := range o.groups {
		g, err := st.CreateGroup(ctx, store.GroupSpec{
			PathPrefix: fmt.Sprintf("/g%d", i), Limit: store.MaxLimit,
			Response: store.Response{Responder: store.ResponderStatic, Status: http.StatusOK},
		})
		if err != nil {
			return nil, err
		}
		if _, err := st.StartGroup(ctx, g.ID); err != nil {
			return nil, err
		}
	}
	router, err := group.NewRouter(ctx, st)
	if err != nil {
		return nil, err
	}
	srv, err := capture.NewServer(ctx, st, router, capture.Options{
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
	}, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if err != nil {
		return nil, err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &skopos{addr: ln.Addr().String(), dir: dir, temp: temp, st: st, srv: srv, ran: make(chan struct{})}
	go func() {
		defer close(s.ran)
		srv.Run(ctx)
	}()
	go func() { _ = srv.HTTP.Serve(srv.Listener(ln)) }()
	return s, nil
}

// stop shuts the server down and writes the queue, so that the report sees
// everything that was recorded.
func (s *skopos) stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.srv.HTTP.Shutdown(ctx); err != nil {
		return err
	}
	if err := s.srv.Close(ctx); err != nil {
		return err
	}
	<-s.ran
	return nil
}

func (s *skopos) report(out *strings.Builder, secs float64) error {
	ctx := context.Background()
	defer s.st.Close() //nolint:errcheck // read-only after the load
	if s.temp {
		defer os.RemoveAll(s.dir) //nolint:errcheck // a temporary directory of this run
	}
	// Windows that reached their limit are closed, so the requests are
	// counted page by page instead of from the open windows.
	var stored int
	for before := int64(0); ; {
		page, err := s.st.Requests(ctx, store.RequestFilter{BeforeID: before, Limit: store.MaxListRequests})
		if err != nil {
			return err
		}
		stored += len(page)
		if len(page) < store.MaxListRequests {
			break
		}
		before = page[len(page)-1].ID
	}
	drops, err := s.st.Drops(ctx)
	if err != nil {
		return err
	}
	byReason := map[store.DropReason]int64{}
	for _, d := range drops {
		byReason[d.Reason] += d.Count
	}
	reasons := make([]string, 0, len(byReason))
	for r, n := range byReason {
		reasons = append(reasons, fmt.Sprintf("%s %d", r, n))
	}
	sort.Strings(reasons)
	bytes, err := s.st.StoredBytes(ctx)
	if err != nil {
		return err
	}
	var files int64
	for _, name := range []string{sqlite.FileName, sqlite.FileName + "-wal"} {
		if fi, err := os.Stat(filepath.Join(s.dir, name)); err == nil {
			files += fi.Size()
		}
	}
	fmt.Fprintf(out, "stored: %d requests (%.0f/s), %.1f MiB captured, database with log %.1f MiB\n",
		stored, float64(stored)/secs, float64(bytes)/(1<<20), float64(files)/(1<<20))
	var dropped int64
	for _, n := range byReason {
		dropped += n
	}
	fmt.Fprintf(out, "dropped: %.0f/s (%s)\n", float64(dropped)/secs, strings.Join(reasons, ", "))
	return nil
}
