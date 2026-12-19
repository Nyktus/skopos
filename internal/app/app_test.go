// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/config"
	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/sqlite"
	"github.com/Koebes26/skopos/internal/tlsca"
	"github.com/Koebes26/skopos/web"
)

func testConfig(t *testing.T, env ...string) *config.Config {
	t.Helper()
	cfg, err := config.Load(append([]string{config.EnvShutdownTimeout + "=2s"}, env...), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The configuration refuses port 0, which no operator needs; tests
	// need it to get free ports.
	cfg.Capture.HTTPAddr = "127.0.0.1:0"
	// Most tests need no HTTPS listener, which would make a CA.
	cfg.Capture.HTTPSAddr = ""
	cfg.UI.Addr = "127.0.0.1:0"
	cfg.DataDir = t.TempDir()
	return cfg
}

type started struct {
	mu    sync.Mutex
	addrs map[Listener]string
	all   chan struct{}
	want  int
}

func (s *started) ready(l Listener, addr net.Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addrs[l] = addr.String()
	if len(s.addrs) == s.want {
		close(s.all)
	}
}

// runApp starts Run and returns the listener addresses and a function that
// stops it and returns its error.
func runApp(t *testing.T, cfg *config.Config) (map[Listener]string, func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	want := 0
	if cfg.Has(config.RoleUI) {
		want++
	}
	if cfg.Has(config.RoleCapture) {
		for _, a := range []string{cfg.Capture.HTTPAddr, cfg.Capture.HTTPSAddr} {
			if a != "" {
				want++
			}
		}
	}
	s := &started{addrs: map[Listener]string{}, all: make(chan struct{}), want: want}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, slog.New(slog.DiscardHandler), s.ready) }()
	select {
	case <-s.all:
	case err := <-done:
		cancel()
		t.Fatalf("Run returned early: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("listeners did not start")
	}
	stop := func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return after cancel")
			return nil
		}
	}
	return s.addrs, stop
}

func get(t *testing.T, url string, user, password string) (int, http.Header) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		req.SetBasicAuth(user, password)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // read to the end below, nothing to report
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header
}

// The UI listener serves the build of the web UI that the binary embeds, or
// says that it has none.
func TestRunServesTheEmbeddedWebUI(t *testing.T) {
	addrs, stop := runApp(t, testConfig(t))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addrs[UI]+"/groups", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if index, err := fs.ReadFile(web.Dist(), "index.html"); err == nil {
		if resp.StatusCode != http.StatusOK || string(body) != string(index) {
			t.Errorf("with a build: status %d, body %.60q", resp.StatusCode, body)
		}
	} else if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "not part of this build") {
		t.Errorf("without a build: status %d, body %.60q", resp.StatusCode, body)
	}
	if err := stop(); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRunServesBothRolesAndStops(t *testing.T) {
	const password = "correct horse battery"
	cfg := testConfig(t, config.EnvAdminPassword+"="+password)
	addrs, stop := runApp(t, cfg)

	if status, _ := get(t, "http://"+addrs[CaptureHTTP]+"/api/health", "", ""); status != http.StatusNotFound {
		t.Errorf("capture listener served the UI health check: %d", status)
	}
	if status, h := get(t, "http://"+addrs[CaptureHTTP]+"/", "admin", password); status != http.StatusNotFound ||
		h.Get("WWW-Authenticate") != "" {
		t.Errorf("capture listener: status %d, challenge %q", status, h.Get("WWW-Authenticate"))
	}

	ui := "http://" + addrs[UI]
	if status, _ := get(t, ui+"/api/health", "", ""); status != http.StatusOK {
		t.Errorf("health: %d", status)
	}
	if status, _ := get(t, ui+"/", "", ""); status != http.StatusUnauthorized {
		t.Errorf("UI without credentials: %d", status)
	}
	// An unknown path of the API answers the same with or without a build of
	// the web UI in the binary.
	if status, _ := get(t, ui+"/api/nowhere", "admin", password); status != http.StatusNotFound {
		t.Errorf("UI with credentials: %d", status)
	}

	if err := stop(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for role, addr := range addrs {
		d := net.Dialer{Timeout: time.Second}
		if conn, err := d.DialContext(t.Context(), "tcp", addr); err == nil {
			_ = conn.Close()
			t.Errorf("%s listener still accepts connections", role)
		}
	}
}

func TestRunSingleRole(t *testing.T) {
	cfg := testConfig(t, config.EnvRoles+"=capture")
	addrs, stop := runApp(t, cfg)
	if len(addrs) != 1 || addrs[CaptureHTTP] == "" {
		t.Fatalf("listeners = %v", addrs)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// brokenListener fails on the first Accept, as a listener does whose socket
// broke while serving.
type brokenListener struct{ net.Listener }

func (l brokenListener) Accept() (net.Conn, error) {
	return nil, errors.New("accept failed")
}

// closeSignal calls closed when the listener is closed.
type closeSignal struct {
	net.Listener
	closed func()
}

func (l *closeSignal) Close() error {
	defer l.closed()
	return l.Listener.Close()
}

// onError calls do for every record at error level, before the code that
// logged it goes on.
type onError struct {
	slog.Handler
	do func()
}

func (h onError) Enabled(context.Context, slog.Level) bool { return true }

func (h onError) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		h.do()
	}
	return nil
}

func TestRunReportsEveryFailedListener(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// A server that Run shuts down before it noticed its broken listener
	// ends without an error. So Run is held where it logs the first
	// failure, before it shuts anything down, until both servers gave up:
	// Serve closes its listener when it returns.
	var serving sync.WaitGroup
	orig := listen
	t.Cleanup(func() { listen = orig })
	listen = func(ctx context.Context, addr string) (net.Listener, error) {
		ln, err := orig(ctx, addr)
		if err != nil {
			return nil, err
		}
		serving.Add(1)
		return &closeSignal{Listener: brokenListener{ln}, closed: sync.OnceFunc(serving.Done)}, nil
	}
	gaveUp := make(chan struct{})
	logger := slog.New(onError{slog.DiscardHandler, sync.OnceFunc(func() {
		go func() { serving.Wait(); close(gaveUp) }()
		select {
		case <-gaveUp:
		case <-ctx.Done():
		}
	})})

	cfg := testConfig(t)
	// Run must return on its own, without the context ending, and name both
	// listeners.
	err := Run(ctx, cfg, logger, nil)
	if ctx.Err() != nil {
		t.Fatal("Run waited for the context instead of returning on the failure")
	}
	for _, want := range []string{"capture_http listener: accept failed", "ui listener: accept failed"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Run = %v, want it to contain %q", err, want)
		}
	}
}

func TestRunFailsOnPortConflict(t *testing.T) {
	var lc net.ListenConfig
	busy, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()

	cfg := testConfig(t)
	cfg.UI.Addr = busy.Addr().String()
	ready := false
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = Run(ctx, cfg, slog.New(slog.DiscardHandler), func(Listener, net.Addr) { ready = true })
	if err == nil || !strings.Contains(err.Error(), "ui listener") {
		t.Fatalf("Run = %v, want a ui listener error", err)
	}
	if ready {
		t.Error("a listener served although another one could not open")
	}
}

func TestRunFailsWithoutStore(t *testing.T) {
	cfg := testConfig(t)
	// A file where the data directory should be.
	cfg.DataDir = filepath.Join(cfg.DataDir, "file")
	if err := os.WriteFile(cfg.DataDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ready := false
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := Run(ctx, cfg, slog.New(slog.DiscardHandler), func(Listener, net.Addr) { ready = true })
	if err == nil || !strings.Contains(err.Error(), "store") {
		t.Fatalf("Run = %v, want a store error", err)
	}
	if ready {
		t.Error("a listener served although the store could not open")
	}
}

// TestRunRecordsAndFlushesOnShutdown: a request to a running group is
// answered by the group and reaches the store before Run returns, even when
// the writer had no time to write it on its own.
func TestRunRecordsAndFlushesOnShutdown(t *testing.T) {
	cfg := testConfig(t, config.EnvRoles+"=capture")
	st, err := sqlite.Open(t.Context(), sqlite.Options{Dir: cfg.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateGroup(t.Context(), store.GroupSpec{
		PathPrefix: "/hook", Limit: 5,
		Response: store.Response{Responder: store.ResponderStatic, Status: http.StatusAccepted},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.StartGroup(t.Context(), g.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	addrs, stop := runApp(t, cfg)
	capture := "http://" + addrs[CaptureHTTP]
	if status, _ := get(t, capture+"/hook/x", "", ""); status != http.StatusAccepted {
		t.Errorf("recorded request: %d", status)
	}
	if status, _ := get(t, capture+"/other", "", ""); status != http.StatusNotFound {
		t.Errorf("request without group: %d", status)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	st, err = sqlite.Open(t.Context(), sqlite.Options{Dir: cfg.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close() //nolint:errcheck // test cleanup
	list, err := st.Requests(t.Context(), store.RequestFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || string(list[0].Path) != "/hook/x" || list[0].ResponseStatus != http.StatusAccepted {
		t.Errorf("stored %+v", list)
	}
	drops, err := st.Drops(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(drops) != 1 || drops[0].Reason != store.DropNoGroup || drops[0].Count != 1 {
		t.Errorf("drops %+v", drops)
	}
}

// TestRunReportsUnwrittenQueue: when the queue cannot be written within the
// shutdown timeout, Run says so instead of returning as if all was stored.
func TestRunReportsUnwrittenQueue(t *testing.T) {
	cfg := testConfig(t, config.EnvRoles+"=capture")
	_, stop := runApp(t, cfg)
	// Too short for the writer to finish; listeners without connections
	// still shut down at once.
	cfg.ShutdownTimeout = time.Nanosecond
	err := stop()
	if err == nil || !strings.Contains(err.Error(), "queue was not written") {
		t.Errorf("Run = %v, want the unwritten queue reported", err)
	}
}

const apiPassword = "correct horse battery"

// apiCall sends a request to the API of the UI and decodes the answer.
func apiCall(t *testing.T, method, url, body string, v any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("admin", apiPassword)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // read to the end below, nothing to report
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if v != nil {
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatalf("%s %s: %v in %s", method, url, err, b)
		}
	}
	return resp.StatusCode
}

// TestRunAPIChangesCapture: a group created and started through the API
// records at once, because the API tells the capture role of the change;
// the request then shows in the API with the storage it takes.
func TestRunAPIChangesCapture(t *testing.T) {
	cfg := testConfig(t, config.EnvAdminPassword+"="+apiPassword)
	addrs, stop := runApp(t, cfg)
	ui, capture := "http://"+addrs[UI], "http://"+addrs[CaptureHTTP]

	var created struct {
		Group struct {
			ID int64 `json:"id"`
		} `json:"group"`
		CaptureUpdated bool `json:"capture_updated"`
	}
	if c := apiCall(t, http.MethodPost, ui+"/api/groups", `{"path_prefix":"/hook"}`, &created); c != http.StatusCreated || !created.CaptureUpdated {
		t.Fatalf("create: %d %+v", c, created)
	}
	if status, _ := get(t, capture+"/hook", "", ""); status != http.StatusNotFound {
		t.Errorf("stopped group answered %d", status)
	}
	if c := apiCall(t, http.MethodPost, ui+"/api/groups/start-all", "", nil); c != http.StatusOK {
		t.Fatalf("start-all: %d", c)
	}
	if status, _ := get(t, capture+"/hook/x", "", ""); status != http.StatusOK {
		t.Errorf("started group answered %d", status)
	}

	var list struct {
		Requests []struct {
			ID   int64  `json:"id"`
			Path []byte `json:"path"`
		} `json:"requests"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(list.Requests) == 0 && time.Now().Before(deadline) {
		apiCall(t, http.MethodGet, ui+"/api/requests", "", &list)
		if len(list.Requests) == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if len(list.Requests) != 1 || string(list.Requests[0].Path) != "/hook/x" {
		t.Fatalf("requests %+v", list)
	}
	var status struct {
		Storage struct {
			Stored  int64  `json:"stored"`
			Pending *int64 `json:"pending"`
			Limit   int64  `json:"limit"`
		} `json:"storage"`
		Drops []struct {
			Reason string `json:"reason"`
		} `json:"drops"`
	}
	apiCall(t, http.MethodGet, ui+"/api/status", "", &status)
	if status.Storage.Stored == 0 || status.Storage.Pending == nil || status.Storage.Limit != cfg.MaxStorageBytes {
		t.Errorf("status %+v", status)
	}

	// The analysis after writing makes a request findable by its text and
	// its findings, without a restart and without a reload.
	if status, _ := get(t, capture+"/hook/../../etc/passwd", "", ""); status != http.StatusOK {
		t.Errorf("started group answered %d", status)
	}
	var found struct {
		Requests []struct {
			ID       int64    `json:"id"`
			Analyzed bool     `json:"analyzed"`
			Findings []string `json:"findings"`
		} `json:"requests"`
	}
	var index struct {
		Index *struct {
			Pending int64 `json:"pending"`
		} `json:"index"`
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		apiCall(t, http.MethodGet, ui+"/api/requests?q=etc%2Fpasswd&finding=path_traversal", "", &found)
		apiCall(t, http.MethodGet, ui+"/api/status", "", &index)
		if len(found.Requests) == 1 && index.Index != nil && index.Index.Pending == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(found.Requests) != 1 || !found.Requests[0].Analyzed || index.Index == nil || index.Index.Pending != 0 {
		t.Errorf("search after capture: %+v, index %+v", found, index.Index)
	}

	var deleted struct {
		DeletedRequests int64 `json:"deleted_requests"`
	}
	apiCall(t, http.MethodDelete, ui+"/api/groups/"+strconv.FormatInt(created.Group.ID, 10), "", &deleted)
	if deleted.DeletedRequests != 2 {
		t.Errorf("deleted %+v", deleted)
	}
	if status, _ := get(t, capture+"/hook/x", "", ""); status != http.StatusNotFound {
		t.Errorf("deleted group answered %d", status)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestRunStreamsChanges: the UI listener streams the kinds of changes, from
// the group service and from the capture role; the capture listener has no
// stream; a stop ends an open stream within the shutdown timeout.
func TestRunStreamsChanges(t *testing.T) {
	cfg := testConfig(t, config.EnvAdminPassword+"="+apiPassword)
	addrs, stop := runApp(t, cfg)
	ui, capture := "http://"+addrs[UI], "http://"+addrs[CaptureHTTP]

	// The capture listener answers the path of the stream like any other
	// path that nothing records.
	codeOf := func(url string) (int, string) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close() //nolint:errcheck // read to the end below
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	streamCode, streamBody := codeOf(capture + "/api/events")
	otherCode, otherBody := codeOf(capture + "/nothing-here")
	if streamCode != http.StatusNotFound || streamCode != otherCode || streamBody != otherBody {
		t.Errorf("capture /api/events: %d %q, other path: %d %q", streamCode, streamBody, otherCode, otherBody)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ui+"/api/events", nil)
	req.SetBasicAuth("admin", apiPassword)
	resp, err := http.DefaultClient.Do(req) //nolint:bodyclose // closed by the deferred call below
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // the stream ends with the server
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	lines := make(chan string, 16)
	go func() {
		defer close(lines)
		b := make([]byte, 4096)
		var rest string
		for {
			n, err := resp.Body.Read(b)
			rest += string(b[:n])
			for {
				i := strings.Index(rest, "\n")
				if i < 0 {
					break
				}
				lines <- rest[:i]
				rest = rest[i+1:]
			}
			if err != nil {
				return
			}
		}
	}()
	// waitData returns the data of the next event that names kind.
	waitData := func(kind string) {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended while waiting for %s", kind)
				}
				if strings.HasPrefix(l, "data: ") && strings.Contains(l, `"`+kind+`"`) {
					return
				}
			case <-timer.C:
				t.Fatalf("no event with %s", kind)
			}
		}
	}

	if c := apiCall(t, http.MethodPost, ui+"/api/groups", `{"path_prefix":"/hook"}`, nil); c != http.StatusCreated {
		t.Fatalf("create: %d", c)
	}
	waitData("groups")
	if c := apiCall(t, http.MethodPost, ui+"/api/groups/start-all", "", nil); c != http.StatusOK {
		t.Fatalf("start-all: %d", c)
	}
	waitData("groups")
	if status, _ := get(t, capture+"/hook/x", "", ""); status != http.StatusOK {
		t.Fatalf("started group answered %d", status)
	}
	waitData("requests")
	// Counts alone are a change of the status.
	if status, _ := get(t, capture+"/elsewhere", "", ""); status != http.StatusNotFound {
		t.Fatalf("no group answered %d", status)
	}
	waitData("status")

	start := time.Now()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	// Without ending the stream, the shutdown would wait for its deadline.
	if d := time.Since(start); d > cfg.ShutdownTimeout/2 {
		t.Errorf("stop with an open stream took %v", d)
	}
}

func TestRunServesHTTPS(t *testing.T) {
	cfg := testConfig(t)
	cfg.Capture.HTTPSAddr = "127.0.0.1:0"
	st, err := sqlite.Open(t.Context(), sqlite.Options{Dir: cfg.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateGroup(t.Context(), store.GroupSpec{
		PathPrefix: "/", Host: "api.example", Limit: 5,
		Response: store.Response{Responder: store.ResponderStatic, Status: http.StatusAccepted},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.StartGroup(t.Context(), g.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	addrs, stop := runApp(t, cfg)
	if addrs[CaptureHTTP] == "" || addrs[CaptureHTTPS] == "" {
		t.Fatalf("listeners = %v", addrs)
	}
	// The CA is in the data directory, and a client that trusts it
	// verifies the leaf for the host it asked for.
	pemBytes, err := os.ReadFile(filepath.Join(cfg.DataDir, tlsca.CertFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{tlsca.CertFile, tlsca.KeyFile} {
		if fi, err := os.Stat(filepath.Join(cfg.DataDir, name)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", name, fi, err)
		}
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pemBytes) {
		t.Fatal("no certificate in the CA file")
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "api.example", MinVersion: tls.VersionTLS12},
	}}
	_, port, _ := net.SplitHostPort(addrs[CaptureHTTPS])
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://127.0.0.1:"+port+"/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "api.example"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("HTTPS request: %d", resp.StatusCode)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	st, err = sqlite.Open(t.Context(), sqlite.Options{Dir: cfg.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close() //nolint:errcheck // test cleanup
	list, err := st.Requests(t.Context(), store.RequestFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].TLS == nil || string(list[0].TLS.ServerName) != "api.example" {
		t.Errorf("stored %+v", list)
	}
}

func TestRunRefusesBrokenCA(t *testing.T) {
	cfg := testConfig(t)
	cfg.Capture.HTTPSAddr = "127.0.0.1:0"
	if err := os.WriteFile(filepath.Join(cfg.DataDir, tlsca.KeyFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ready := false
	err := Run(t.Context(), cfg, slog.New(slog.DiscardHandler), func(Listener, net.Addr) { ready = true })
	if err == nil || !strings.Contains(err.Error(), tlsca.CertFile) {
		t.Fatalf("Run = %v, want an error about the CA", err)
	}
	if ready {
		t.Error("a listener served although the CA was broken")
	}
}

func TestOpenAllClosesOnAFailedWrap(t *testing.T) {
	orig := listen
	t.Cleanup(func() { listen = orig })
	var opened []net.Listener
	listen = func(ctx context.Context, addr string) (net.Listener, error) {
		ln, err := orig(ctx, addr)
		if err == nil {
			opened = append(opened, ln)
		}
		return ln, err
	}
	servers := []listener{
		{name: CaptureHTTP, addr: "127.0.0.1:0"},
		{name: CaptureHTTPS, addr: "127.0.0.1:0", wrap: func(net.Listener) (net.Listener, error) {
			return nil, errors.New("no TLS")
		}},
	}
	err := openAll(t.Context(), servers)
	if err == nil || !strings.Contains(err.Error(), "capture_https listener: no TLS") {
		t.Fatalf("openAll = %v", err)
	}
	if len(opened) != 2 {
		t.Fatalf("%d listeners opened", len(opened))
	}
	for _, ln := range opened {
		d := net.Dialer{Timeout: time.Second}
		if c, err := d.DialContext(t.Context(), "tcp", ln.Addr().String()); err == nil {
			_ = c.Close()
			t.Errorf("listener on %s left open", ln.Addr())
		}
	}
}

// TestRunDeletesForGood sends a request with a secret, deletes it through
// the API and waits until the files of the running process hold nothing of
// it. The capture listener does not know the endpoints that delete.
func TestRunDeletesForGood(t *testing.T) {
	cfg := testConfig(t, config.EnvAdminPassword+"="+apiPassword)
	addrs, stop := runApp(t, cfg)
	ui, capture := "http://"+addrs[UI], "http://"+addrs[CaptureHTTP]
	if c := apiCall(t, http.MethodPost, ui+"/api/groups", `{"path_prefix":"/hook"}`, nil); c != http.StatusCreated {
		t.Fatalf("create: %d", c)
	}
	if c := apiCall(t, http.MethodPost, ui+"/api/groups/start-all", "", nil); c != http.StatusOK {
		t.Fatalf("start-all: %d", c)
	}
	const secret = "SECRET-THAT-MUST-GO"
	if c := apiCall(t, http.MethodPost, capture+"/hook/x", secret, nil); c != http.StatusOK {
		t.Fatalf("capture: %d", c)
	}
	inFiles := func() bool {
		for _, suffix := range []string{"", "-wal"} {
			b, err := os.ReadFile(filepath.Join(cfg.DataDir, sqlite.FileName+suffix)) //nolint:gosec // G304: the directory of the test
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if strings.Contains(string(b), secret) {
				return true
			}
		}
		return false
	}
	// wait asks until the condition holds.
	wait := func(what string, holds func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !holds() {
			if time.Now().After(deadline) {
				t.Fatalf("gave up waiting: %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	var list struct {
		Requests []struct {
			ID       int64 `json:"id"`
			Analyzed bool  `json:"analyzed"`
		} `json:"requests"`
	}
	wait("the request is stored and analyzed", func() bool {
		apiCall(t, http.MethodGet, ui+"/api/requests?q=secret-that", "", &list)
		return len(list.Requests) == 1 && list.Requests[0].Analyzed
	})
	if !inFiles() {
		t.Fatal("the secret is not in the files before it is deleted; the test shows nothing")
	}
	path := "/api/requests/" + strconv.FormatInt(list.Requests[0].ID, 10)
	if c := apiCall(t, http.MethodDelete, capture+path, "", nil); c != http.StatusNotFound {
		t.Errorf("the capture listener answered %d to a deletion", c)
	}
	if c := apiCall(t, http.MethodGet, ui+path, "", nil); c != http.StatusOK {
		t.Fatalf("a deletion on the capture listener had an effect: %d", c)
	}
	if c := apiCall(t, http.MethodDelete, ui+path, "", nil); c != http.StatusOK {
		t.Fatalf("delete: %d", c)
	}
	wait("the files hold nothing of the request", func() bool { return !inFiles() })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
