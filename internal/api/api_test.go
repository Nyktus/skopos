// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/analysis"
	"github.com/Koebes26/skopos/internal/auth"
	"github.com/Koebes26/skopos/internal/forwarded"
	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/sqlite"
	"github.com/Koebes26/skopos/internal/ui"
)

type env struct {
	t       *testing.T
	st      store.Store
	h       http.Handler
	reloads atomic.Int64
	// settingsReloads counts the changes of the settings that the capture
	// role was told of.
	settingsReloads atomic.Int64
	// failReload makes the capture role refuse the next changes.
	failReload atomic.Bool
	pending    int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := sqlite.Open(t.Context(), sqlite.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	e := &env{t: t, st: st, pending: 5}
	svc := group.NewService(st, func(context.Context) error {
		e.reloads.Add(1)
		if e.failReload.Load() {
			return errors.New("reload failed")
		}
		return nil
	})
	e.h = Handler(Options{
		Store: st, Groups: svc, StorageLimit: 1 << 30, Logger: slog.New(slog.DiscardHandler),
		Usage: func(ctx context.Context) (int64, *int64, error) {
			n, err := st.StoredBytes(ctx)
			return n, &e.pending, err
		},
		CaptureProxies: &forwarded.Trust{
			Ranges: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("2001:db8::/32")},
			Header: forwarded.Forwarded,
		},
		UIProxies: &forwarded.Trust{Header: forwarded.XForwardedFor},
		SettingsChanged: func(context.Context) error {
			e.settingsReloads.Add(1)
			if e.failReload.Load() {
				return errors.New("reload failed")
			}
			return nil
		},
	})
	return e
}

// do sends a request to the API. A body is sent as JSON.
func (e *env) do(method, target, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequestWithContext(e.t.Context(), method, target, strings.NewReader(body))
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

// want sends a request, checks the status and decodes the answer into v.
func (e *env) want(status int, method, target, body string, v any) *httptest.ResponseRecorder {
	e.t.Helper()
	w := e.do(method, target, body)
	if w.Code != status {
		e.t.Fatalf("%s %s: status %d, want %d: %s", method, target, w.Code, status, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		e.t.Fatalf("%s %s: content type %q", method, target, ct)
	}
	if v != nil {
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			e.t.Fatalf("%s %s: %v in %s", method, target, err, w.Body)
		}
	}
	return w
}

// wantError checks the status and the code of an error answer and returns
// its message.
func (e *env) wantError(status int, code, method, target, body string) string {
	e.t.Helper()
	var out errorBody
	e.want(status, method, target, body, &out)
	if out.Error.Code != code {
		e.t.Errorf("%s %s: code %q, want %q", method, target, out.Error.Code, code)
	}
	return out.Error.Message
}

func (e *env) createGroup(prefix string) groupJSON {
	e.t.Helper()
	var out changedGroup
	e.want(http.StatusCreated, http.MethodPost, "/api/groups", `{"path_prefix":"`+prefix+`"}`, &out)
	return out.Group
}

func TestGroupLifecycle(t *testing.T) {
	e := newEnv(t)
	var list struct {
		Groups []groupJSON `json:"groups"`
	}
	if w := e.want(http.StatusOK, http.MethodGet, "/api/groups", "", &list); w.Body.String() != `{"groups":[]}`+"\n" {
		t.Fatalf("groups of an empty store: %s", w.Body)
	}

	all := e.createGroup("/")
	var created changedGroup
	e.want(http.StatusCreated, http.MethodPost, "/api/groups", `{"path_prefix":"/hook/","host":"API.Example:80","limit":3,
		"response":{"responder":"static","status":201,"headers":[{"name":"X-A","value":"1"}],"body":"aGk="}}`, &created)
	g := created.Group
	if !created.CaptureUpdated || g.PathPrefix != "/hook" || g.Host != "api.example" || g.Limit != 3 ||
		g.Response.Status != 201 || string(g.Response.Body) != "hi" || len(g.Response.Headers) != 1 ||
		g.Running || g.Window != nil || g.LastStop != nil || g.Position != 0 {
		t.Fatalf("created %+v", created)
	}
	// A new group goes above the group on "/". Defaults of a new group.
	if all.Limit != DefaultLimit || all.Response.Status != DefaultStatus || all.Response.Responder != "static" ||
		all.Response.Headers == nil || all.Response.Body == nil {
		t.Errorf("defaults %+v", all)
	}

	var started changedGroup
	e.want(http.StatusOK, http.MethodPost, fmt.Sprintf("/api/groups/%d/start", g.ID), "", &started)
	if !started.Group.Running || started.Group.Window == nil || started.Group.Window.Limit != 3 {
		t.Errorf("started %+v", started.Group)
	}
	e.want(http.StatusOK, http.MethodPost, fmt.Sprintf("/api/groups/%d/stop", g.ID), "{}", &started)
	if started.Group.Running || started.Group.LastStop == nil || *started.Group.LastStop != "manual" {
		t.Errorf("stopped %+v", started.Group)
	}
	if lw := started.Group.LastWindow; lw == nil || lw.Limit != 3 || lw.StopReason == nil || *lw.StopReason != "manual" || lw.StoppedAt == nil {
		t.Errorf("last window of the stopped group %+v", lw)
	}

	var ch changed
	e.want(http.StatusOK, http.MethodPost, "/api/groups/start-all", "", &ch)
	e.want(http.StatusOK, http.MethodGet, "/api/groups", "", &list)
	for _, g := range list.Groups {
		if !g.Running {
			t.Errorf("not running after start-all: %+v", g)
		}
	}
	e.want(http.StatusOK, http.MethodPost, "/api/groups/stop-all", "", &ch)
	e.want(http.StatusOK, http.MethodPut, "/api/groups/order", fmt.Sprintf(`{"ids":[%d,%d]}`, all.ID, g.ID), &ch)
	e.want(http.StatusOK, http.MethodGet, "/api/groups", "", &list)
	if list.Groups[0].ID != all.ID || list.Groups[0].Running {
		t.Errorf("after order and stop-all: %+v", list.Groups)
	}
	e.wantError(http.StatusConflict, "conflict", http.MethodPut, "/api/groups/order", fmt.Sprintf(`{"ids":[%d]}`, g.ID))
	e.wantError(http.StatusBadRequest, "invalid", http.MethodPut, "/api/groups/order", `{}`)

	// A change names every setting.
	path := fmt.Sprintf("/api/groups/%d", g.ID)
	e.wantError(http.StatusBadRequest, "invalid", http.MethodPut, path, `{"path_prefix":"/x","limit":5}`)
	e.wantError(http.StatusBadRequest, "invalid", http.MethodPut, path,
		`{"path_prefix":"/x","host":"","limit":5,"response":{"responder":"static","status":200,"headers":[{"name":"A"}],"body":""}}`)
	var updated changedGroup
	e.want(http.StatusOK, http.MethodPut, path,
		`{"path_prefix":"/x","host":"","limit":5,"response":{"responder":"static","status":204,"headers":[],"body":""}}`, &updated)
	if updated.Group.PathPrefix != "/x" || updated.Group.Host != "" || updated.Group.Response.Status != 204 {
		t.Errorf("updated %+v", updated.Group)
	}
	e.wantError(http.StatusConflict, "conflict", http.MethodPost, "/api/groups", `{"path_prefix":"/x"}`)
	if msg := e.wantError(http.StatusBadRequest, "invalid", http.MethodPost, "/api/groups", `{"path_prefix":"/a","limit":0}`); msg != "limit must be from 1 to 10000" {
		t.Errorf("limit 0: %q", msg)
	}
	e.wantError(http.StatusBadRequest, "invalid", http.MethodPost, "/api/groups", `{}`)

	var got groupJSON
	e.want(http.StatusOK, http.MethodGet, path, "", &got)
	if got.ID != g.ID || got.Requests != 0 {
		t.Errorf("get %+v", got)
	}

	// Delete counts the requests it removed; the list shows them before.
	w, err := e.st.StartGroup(t.Context(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.writeRequests(w, "GET / HTTP/1.1\r\n\r\n", "GET / HTTP/1.1\r\n\r\n")
	e.want(http.StatusOK, http.MethodGet, path, "", &got)
	if got.Requests != 2 {
		t.Errorf("requests before delete: %d", got.Requests)
	}
	var deleted struct {
		DeletedRequests int64 `json:"deleted_requests"`
		CaptureUpdated  bool  `json:"capture_updated"`
	}
	e.want(http.StatusOK, http.MethodDelete, path, "", &deleted)
	if deleted.DeletedRequests != 2 || !deleted.CaptureUpdated {
		t.Errorf("deleted %+v", deleted)
	}
	e.wantError(http.StatusNotFound, "not_found", http.MethodDelete, path, "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodGet, path, "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodPost, path+"/start", "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodPost, path+"/stop", "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodPut, path,
		`{"path_prefix":"/x","host":"","limit":5,"response":{"responder":"static","status":200,"headers":[],"body":""}}`)
}

// writeRequests stores requests with the given heads in window w and
// returns their IDs.
func (e *env) writeRequests(w store.Window, heads ...string) []int64 {
	e.t.Helper()
	b := store.Batch{}
	for _, h := range heads {
		b.Requests = append(b.Requests, request(w, []byte(h), nil))
	}
	ids, err := e.st.WriteBatch(e.t.Context(), b)
	if err != nil {
		e.t.Fatal(err)
	}
	return ids
}

func request(w store.Window, head, body []byte) store.Request {
	return store.Request{
		RequestSummary: store.RequestSummary{
			GroupID: w.GroupID, WindowID: w.ID, ReceivedAt: time.UnixMicro(1765000000123456), PeerAddr: "192.0.2.1:4711",
			Proto: []byte("HTTP/1.1"), Method: []byte("GET"), Target: []byte("/"), Path: []byte("/"),
			HeadSize: int64(len(head)), BodySize: int64(len(body)), BodySizeExact: true, ResponseStatus: 200,
		},
		Head: head, Body: body, Trailing: []byte{},
	}
}

func TestCaptureStaleIsASuccess(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	e.failReload.Store(true)
	var out changedGroup
	e.want(http.StatusOK, http.MethodPost, fmt.Sprintf("/api/groups/%d/start", g.ID), "", &out)
	if out.CaptureUpdated || !out.Group.Running {
		t.Errorf("start with a failing capture: %+v", out)
	}
	var ch changed
	e.want(http.StatusOK, http.MethodPost, "/api/groups/stop-all", "", &ch)
	if ch.CaptureUpdated {
		t.Error("stop-all reports capture updated")
	}
	e.want(http.StatusCreated, http.MethodPost, "/api/groups", `{"path_prefix":"/b"}`, &out)
	if out.CaptureUpdated {
		t.Error("create reports capture updated")
	}
	// A change the store refused is an error, not a stale capture.
	e.wantError(http.StatusNotFound, "not_found", http.MethodPost, "/api/groups/999/start", "")
}

func TestContentTypeRequired(t *testing.T) {
	e := newEnv(t)
	for _, ct := range []string{
		"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x",
		"application/jsonx", "application/json-patch+json", "application/json; charset",
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/groups", strings.NewReader(`{"path_prefix":"/a"}`))
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		if w.Code != http.StatusUnsupportedMediaType {
			t.Errorf("content type %q: status %d", ct, w.Code)
		}
	}
	for _, ct := range []string{"application/json", "Application/JSON; charset=utf-8"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/groups/stop-all", nil)
		r.Header.Set("Content-Type", ct)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("content type %q: status %d", ct, w.Code)
		}
	}
}

func TestStrictJSON(t *testing.T) {
	e := newEnv(t)
	for name, body := range map[string]string{
		"unknown member":     `{"path_prefix":"/a","extra":1}`,
		"other case":         `{"Path_Prefix":"/a"}`,
		"duplicate member":   `{"path_prefix":"/a","path_prefix":"/b"}`,
		"trailing data":      `{"path_prefix":"/a"} {}`,
		"not an object":      `["/a"]`,
		"invalid UTF-8":      "{\"path_prefix\":\"/\xff\"}",
		"limit as string":    `{"path_prefix":"/a","limit":"5"}`,
		"limit fraction":     `{"path_prefix":"/a","limit":2.5}`,
		"body not Base64":    `{"path_prefix":"/a","response":{"responder":"static","status":200,"headers":[],"body":"%%"}}`,
		"empty":              ``,
		"truncated":          `{"path_prefix":`,
		"unknown in headers": `{"path_prefix":"/a","response":{"responder":"static","status":200,"headers":[{"name":"A","value":"1","x":1}],"body":""}}`,
	} {
		if msg := e.wantError(http.StatusBadRequest, "malformed_json", http.MethodPost, "/api/groups", body); msg == "" {
			t.Errorf("%s: no message", name)
		}
	}
	// Actions take an empty body or an empty object, nothing else.
	e.wantError(http.StatusBadRequest, "malformed_json", http.MethodPost, "/api/groups/start-all", `{"all":true}`)
	e.wantError(http.StatusBadRequest, "malformed_json", http.MethodPost, "/api/groups/stop-all", `null x`)
}

func TestBodyLimit(t *testing.T) {
	e := newEnv(t)
	body := `{"path_prefix":"/a","x":"` + strings.Repeat("a", MaxBodyBytes) + `"}`
	e.wantError(http.StatusRequestEntityTooLarge, "too_large", http.MethodPost, "/api/groups", body)
	// The largest valid group fits.
	headers := make([]string, group.MaxResponseHeaders)
	for i := range headers {
		headers[i] = fmt.Sprintf(`{"name":"X-%d","value":"%s"}`, i, strings.Repeat("v", group.MaxHeaderValueBytes))
	}
	big := fmt.Sprintf(`{"path_prefix":"/big","host":"%s","limit":1,"response":{"responder":"static","status":200,"headers":[%s],"body":"%s"}}`,
		strings.Repeat("h", 250), strings.Join(headers, ","), base64.StdEncoding.EncodeToString(make([]byte, group.MaxResponseBodyBytes)))
	if len(big) > MaxBodyBytes {
		t.Fatalf("largest group has %d bytes", len(big))
	}
	e.want(http.StatusCreated, http.MethodPost, "/api/groups", big, nil)
}

func TestIDs(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	if g.ID != 1 {
		t.Fatalf("id %d", g.ID)
	}
	for _, id := range []string{"0", "01", "+1", "-1", "1.0", "1e0", "0x1", "9007199254740992", "99999999999999999999", "a", "1%00", "%2B1", "%31"} {
		e.wantError(http.StatusNotFound, "not_found", http.MethodGet, "/api/groups/"+id, "")
		e.wantError(http.StatusNotFound, "not_found", http.MethodGet, "/api/requests/"+id, "")
	}
	e.want(http.StatusOK, http.MethodGet, "/api/groups/1", "", nil)
	e.wantError(http.StatusNotFound, "not_found", http.MethodGet, "/api/groups/9007199254740991", "")
	for _, q := range []string{"group=0", "before=x", "limit=0", "limit=1001", "limit=x", "group=1&group=2", "before=01", "after=0", "after=x", "after=1&after=2", "limit=+10", "limit=%2B10", "limit=010", "limit=%201"} {
		e.wantError(http.StatusBadRequest, "invalid", http.MethodGet, "/api/requests?"+q, "")
	}
}

func TestUnknownEndpoints(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "/api/"},
		{http.MethodGet, "/api/nope"},
		{http.MethodDelete, "/api/groups"},
		{http.MethodPost, "/api/requests/1"},
		{http.MethodGet, "/api/groups/order"},
		{http.MethodGet, "/api/groups/1/start"},
	} {
		e.wantError(http.StatusNotFound, "not_found", tc.method, tc.target, "")
	}
}

// hostile is a set of values that must never come back as they are: markup,
// a script URL, bidirectional and zero-width characters, a terminal escape,
// U+2028, NUL and invalid UTF-8.
var hostile = []string{"<script>alert(1)</script>", "javascript:alert(1)", "\u202egnp.exe", "a\u200bb", "\x1b[31m", "\u2028", "\x00", "\xff\xfe"}

func TestErrorsDoNotRepeatInput(t *testing.T) {
	e := newEnv(t)
	const marker = "MARKER<b>"
	bodies := []string{
		`{"path_prefix":"/a?` + marker + `"}`,
		`{"path_prefix":"` + marker + `"}`,
		`{"path_prefix":"/a","host":"` + marker + `"}`,
		`{"path_prefix":"/a","response":{"responder":"` + marker + `","status":200,"headers":[],"body":""}}`,
		`{"path_prefix":"/a","response":{"responder":"static","status":200,"headers":[{"name":"` + marker + `","value":"1"}],"body":""}}`,
		`{"path_prefix":"/a","response":{"responder":"static","status":200,"headers":[{"name":"X","value":"` + marker + "\\u0001" + `"}],"body":""}}`,
		`{"path_prefix":"/a","` + marker + `":1}`,
		`{"path_prefix":"/a","limit":"` + marker + `"}`,
		`{"` + marker,
	}
	for _, b := range bodies {
		w := e.do(http.MethodPost, "/api/groups", b)
		if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "MARKER") || strings.Contains(w.Body.String(), "<") {
			t.Errorf("%s: %d %s", b, w.Code, w.Body)
		}
	}
}

func TestRequestListAndPaging(t *testing.T) {
	e := newEnv(t)
	a, b := e.createGroup("/a"), e.createGroup("/b")
	wa, _ := e.st.StartGroup(t.Context(), a.ID)
	wb, _ := e.st.StartGroup(t.Context(), b.ID)
	ids := e.writeRequests(wa, "GET /1 HTTP/1.1\r\n\r\n", "GET /2 HTTP/1.1\r\n\r\n", "GET /3 HTTP/1.1\r\n\r\n")
	e.writeRequests(wb, "GET /b HTTP/1.1\r\n\r\n")

	var page struct {
		Requests   []summaryJSON `json:"requests"`
		NextBefore *int64        `json:"next_before"`
	}
	e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests?group=%d&limit=2", a.ID), "", &page)
	if len(page.Requests) != 2 || page.Requests[0].ID != ids[2] || page.NextBefore == nil || *page.NextBefore != ids[1] {
		t.Fatalf("first page %+v", page)
	}
	if r := page.Requests[0]; r.ReceivedAt != "2025-12-06T05:46:40.123456Z" || string(r.Method) != "GET" || r.Host != nil {
		t.Errorf("summary %+v", r)
	}
	e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests?group=%d&limit=2&before=%d", a.ID, *page.NextBefore), "", &page)
	if len(page.Requests) != 1 || page.Requests[0].ID != ids[0] || page.NextBefore != nil {
		t.Fatalf("second page %+v", page)
	}
	// What arrived after the top of a list, newest first; with a limit, the
	// newest of them, and next_before continues within the same bounds.
	e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests?group=%d&after=%d", a.ID, ids[0]), "", &page)
	if len(page.Requests) != 2 || page.Requests[0].ID != ids[2] || page.Requests[1].ID != ids[1] || page.NextBefore != nil {
		t.Fatalf("after %d: %+v", ids[0], page)
	}
	e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests?group=%d&after=%d&limit=1", a.ID, ids[0]), "", &page)
	if len(page.Requests) != 1 || page.Requests[0].ID != ids[2] || page.NextBefore == nil || *page.NextBefore != ids[2] {
		t.Fatalf("after %d, limit 1: %+v", ids[0], page)
	}
	e.want(http.StatusOK, http.MethodGet, "/api/requests", "", &page)
	if len(page.Requests) != 4 {
		t.Errorf("all requests: %d", len(page.Requests))
	}
	if w := e.want(http.StatusOK, http.MethodGet, "/api/requests?group=999", "", nil); w.Body.String() != `{"requests":[],"next_before":null}`+"\n" {
		t.Errorf("unknown group: %s", w.Body)
	}
}

func TestStatus(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	at := time.UnixMicro(1765000000000001)
	_, err := e.st.WriteBatch(t.Context(), store.Batch{
		Requests: []store.Request{request(w, []byte("GET / HTTP/1.1\r\n\r\n"), []byte("body"))},
		Drops: []store.Drop{
			{Reason: store.DropNoGroup, Count: 3, At: at},
			{Reason: store.DropStoreError, GroupID: g.ID, Count: 2, At: at},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Storage struct {
			Stored  int64  `json:"stored"`
			Pending *int64 `json:"pending"`
			Limit   int64  `json:"limit"`
		} `json:"storage"`
		Drops []dropJSON `json:"drops"`
	}
	e.want(http.StatusOK, http.MethodGet, "/api/status", "", &out)
	if out.Storage.Stored != 22 || out.Storage.Pending == nil || *out.Storage.Pending != 5 || out.Storage.Limit != 1<<30 {
		t.Errorf("storage %+v", out.Storage)
	}
	if len(out.Drops) != 2 {
		t.Fatalf("drops %+v", out.Drops)
	}
	for _, d := range out.Drops {
		switch d.Reason {
		case "no_group":
			if d.GroupID != nil || d.Count != 3 {
				t.Errorf("no_group %+v", d)
			}
		case "store_error":
			if d.GroupID == nil || *d.GroupID != g.ID || d.Count != 2 || d.LastAt != "2025-12-06T05:46:40.000001Z" {
				t.Errorf("store_error %+v", d)
			}
		default:
			t.Errorf("drop %+v", d)
		}
	}
}

// readAll reads a body served for download.
func readAll(t *testing.T, w *httptest.ResponseRecorder) []byte {
	t.Helper()
	b, err := io.ReadAll(w.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBodyDownload(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	body := []byte("5\r\n<svg>\r\n5;x\r\n\xff\x00\u202e\r\n0\r\n\r\n")
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{
		request(w, []byte("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"), body),
		request(w, []byte("POST / HTTP/1.1\r\nContent-Length: 5\r\n\r\n"), []byte("<svg>")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, name string
		want       []byte
	}{
		{fmt.Sprintf("/api/requests/%d/body", ids[0]), fmt.Sprintf("request-%d-body.bin", ids[0]), body},
		{fmt.Sprintf("/api/requests/%d/body/decoded", ids[0]), fmt.Sprintf("request-%d-body-decoded.bin", ids[0]), []byte("<svg>\xff\x00\u202e")},
		{fmt.Sprintf("/api/requests/%d/body", ids[1]), fmt.Sprintf("request-%d-body.bin", ids[1]), []byte("<svg>")},
	} {
		resp := e.do(http.MethodGet, tc.path, "")
		if resp.Code != http.StatusOK || !bytes.Equal(readAll(t, resp), tc.want) {
			t.Errorf("%s: %d %q", tc.path, resp.Code, resp.Body)
		}
		h := resp.Header()
		if h.Get("Content-Type") != "application/octet-stream" ||
			h.Get("Content-Disposition") != `attachment; filename="`+tc.name+`"` || h.Get("Accept-Ranges") != "bytes" {
			t.Errorf("%s: headers %v", tc.path, h)
		}
	}
	// Ranges let a large body be read in parts.
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("/api/requests/%d/body", ids[1]), nil)
	r.Header.Set("Range", "bytes=1-2")
	resp := httptest.NewRecorder()
	e.h.ServeHTTP(resp, r)
	if resp.Code != http.StatusPartialContent || resp.Body.String() != "sv" {
		t.Errorf("range: %d %q", resp.Code, resp.Body)
	}
	e.wantError(http.StatusConflict, "conflict", http.MethodGet, fmt.Sprintf("/api/requests/%d/body/decoded", ids[1]), "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodGet, "/api/requests/999/body", "")
}

func (e *env) detail(id int64) (detailJSON, string) {
	e.t.Helper()
	var d detailJSON
	w := e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests/%d", id), "", &d)
	return d, w.Body.String()
}

func at(b []byte, s *span) string {
	if s == nil {
		return "<nil>"
	}
	return string(b[s[0]:s[1]])
}

func TestDetailOffsets(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	head := "\r\nPOST /a?x=%3Cb%3E&y&z=%zz HTTP/1.1\r\nHost: h\r\nCookie: a=1;  b\r\nX:  folded\r\n  on\r\nNoColon\r\n\r\n"
	ids := e.writeRequests(w, head)
	d, _ := e.detail(ids[0])
	hb := d.Head
	p := d.Parsed
	if string(hb) != head || !p.Complete || p.End != len(head) || p.LeadingEmptyLines != 1 {
		t.Fatalf("parsed %+v", p)
	}
	if at(hb, p.Method) != "POST" || at(hb, p.Target) != "/a?x=%3Cb%3E&y&z=%zz" || at(hb, p.Proto) != "HTTP/1.1" {
		t.Errorf("request line %v %v %v", p.Method, p.Target, p.Proto)
	}
	if len(p.Fields) != 4 {
		t.Fatalf("fields %+v", p.Fields)
	}
	if f := p.Fields[0]; at(hb, &f.Name) != "Host" || at(hb, f.Value) != "h" || at(hb, &f.Line) != "Host: h\r\n" {
		t.Errorf("host field %+v", f)
	}
	if f := p.Fields[2]; f.Value != nil || !f.Folded || string(f.Joined) != "folded on" {
		t.Errorf("folded field %+v", f)
	}
	if f := p.Fields[3]; !f.NoColon || f.Value != nil || f.Joined != nil || at(hb, &f.Name) != "NoColon" {
		t.Errorf("field without colon %+v", f)
	}
	q := p.Query
	if len(q) != 3 || at(hb, q[0].Name) != "x" || at(hb, q[0].Value) != "%3Cb%3E" || string(q[0].DecodedValue) != "<b>" || !q[0].Valid {
		t.Errorf("query %+v", q)
	}
	if q[1].HasValue || q[1].Value != nil || q[1].DecodedName != nil {
		t.Errorf("query without value %+v", q[1])
	}
	if q[2].Valid || q[2].DecodedValue != nil {
		t.Errorf("query with invalid escape %+v", q[2])
	}
	c := p.Cookies
	if len(c) != 2 || at(hb, c[0].Name) != "a" || at(hb, c[0].Value) != "1" || at(hb, c[1].Name) != "b" || c[1].HasValue {
		t.Errorf("cookies %+v", c)
	}
	codes := map[string]anomalyJSON{}
	for _, a := range d.Anomalies {
		codes[a.Code] = a
	}
	if a := codes["leading_empty_lines"]; a.Count != 1 || a.In != "head" || len(a.Ranges) != 1 || at(hb, &a.Ranges[0]) != "\r\n" {
		t.Errorf("leading %+v", a)
	}
	if a := codes["obs_fold"]; a.Count != 1 || at(hb, &a.Ranges[0]) != "X:  folded\r\n  on\r\n" {
		t.Errorf("fold %+v", a)
	}
	if a := codes["field_without_colon"]; a.Count != 1 {
		t.Errorf("no colon %+v", a)
	}
	if len(codes) != 3 {
		t.Errorf("anomalies %+v", d.Anomalies)
	}
	if d.Body.Framing != framingNone || d.Body.Chunks != nil || d.Body.Decode != nil {
		t.Errorf("body %+v", d.Body)
	}
}

func TestDetailAnomalies(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	head := []byte("POST / HTTP/1.1\nHost: a\r\nhost: b\r\nHost : c\r\nContent-Length: 3\r\nTransfer-Encoding: chunked\r\ncontent-length: 4\r\nTran\u017ffer-Encoding: x\r\n\r\n")
	body := []byte("2;ext=1\r\nab\r\n0\r\nT: 1\r\n\r\n")
	req := request(w, head, body)
	req.BodySize, req.TrailingSize, req.Trailing = 999, 7, []byte("GET /x")
	cut := request(w, []byte("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"), []byte("2\r\nabX"))
	incomplete := request(w, []byte("GET / HTTP/1.1\r\nHost:"), nil)
	leadingLF := request(w, []byte("\nGET / HTTP/1.1\r\n\r\n"), nil)
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{req, cut, incomplete, leadingLF}})
	if err != nil {
		t.Fatal(err)
	}

	d, _ := e.detail(ids[0])
	codes := map[string]anomalyJSON{}
	for _, a := range d.Anomalies {
		codes[a.Code] = a
	}
	for code, count := range map[string]int{
		"bare_lf": 1, "space_before_colon": 1, "duplicate_host": 2, "duplicate_content_length": 2,
		"content_length_with_transfer_encoding": 3, "chunk_extension": 1, "chunked_trailer_fields": 1,
		"body_truncated": 1, "trailing_bytes": 1,
	} {
		if a, ok := codes[code]; !ok || a.Count != count {
			t.Errorf("%s: %+v", code, a)
		}
	}
	if len(codes) != 9 {
		t.Errorf("anomalies %+v", d.Anomalies)
	}
	if a := codes["bare_lf"]; at(head, &a.Ranges[0]) != "\n" || a.Ranges[0][0] != 15 {
		t.Errorf("bare LF %+v", a)
	}
	if a := codes["chunk_extension"]; a.In != "body" || at(body, &a.Ranges[0]) != "2;ext=1\r\n" {
		t.Errorf("extension %+v", a)
	}
	b := d.Body
	if b.Framing != framingChunked || *b.Decode != decodeComplete || *b.DecodedSize != 2 || len(b.Chunks) != 2 ||
		at(body, &b.Chunks[0].Data) != "ab" || len(b.TrailerFields) != 1 || at(body, b.TrailerFields[0].Value) != "1" {
		t.Errorf("body %+v", b)
	}
	if string(d.Trailing) != "GET /x" {
		t.Errorf("trailing %q", d.Trailing)
	}

	d, _ = e.detail(ids[1])
	if b := d.Body; *b.Decode != decodeMalformed || *b.ErrorAt != 5 || len(b.Chunks) != 1 {
		t.Errorf("broken body %+v", b)
	}
	d, _ = e.detail(ids[2])
	if d.Parsed.Complete || d.Anomalies[0].Code != "head_incomplete" || d.Body.Framing != framingNone {
		t.Errorf("incomplete head %+v %+v", d.Parsed, d.Anomalies)
	}
	d, _ = e.detail(ids[3])
	if len(d.Anomalies) != 2 || d.Anomalies[1].Code != "bare_lf" || d.Anomalies[1].Ranges[0] != (span{0, 1}) {
		t.Errorf("leading bare LF %+v", d.Anomalies)
	}
}

func TestHostileDataStaysData(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	var heads []string
	for _, v := range hostile {
		heads = append(heads, "GET /?q="+v+" HTTP/1.1\r\nX-"+v+": "+v+"\r\nCookie: "+v+"="+v+"\r\n\r\n")
	}
	ids := e.writeRequests(w, heads...)
	for i, id := range ids {
		d, raw := e.detail(id)
		if string(d.Head) != heads[i] {
			t.Errorf("%q: head %q", hostile[i], d.Head)
		}
		// Captured bytes only appear as Base64; nothing of them is in the
		// JSON as text.
		for _, frag := range []string{"<", "script", "javascript", "\u202e", "\u200b", "\x1b", "\u2028", "\x00", "\xff"} {
			if strings.Contains(raw, frag) {
				t.Errorf("%q: answer contains %q: %s", hostile[i], frag, raw)
			}
		}
	}
	var list struct {
		Requests []summaryJSON `json:"requests"`
	}
	resp := e.want(http.StatusOK, http.MethodGet, "/api/requests", "", &list)
	if strings.Contains(resp.Body.String(), "script") || strings.Contains(resp.Body.String(), "<") {
		t.Errorf("list contains captured text: %s", resp.Body)
	}
}

func TestResponseEscaping(t *testing.T) {
	e := newEnv(t)
	// Analyst settings are text in the JSON; markup and line separators
	// are escaped, so that the JSON stays inert wherever it ends up.
	var out changedGroup
	e.want(http.StatusCreated, http.MethodPost, "/api/groups", `{"path_prefix":"/a<b>&\u2028",
		"response":{"responder":"static","status":200,"headers":[{"name":"X","value":"</script>"}],"body":""}}`, &out)
	resp := e.do(http.MethodGet, "/api/groups", "")
	if body := resp.Body.String(); strings.ContainsAny(body, "<>&\u2028") {
		t.Errorf("unescaped: %s", body)
	}
	if out.Group.PathPrefix != "/a<b>&\u2028" {
		t.Errorf("prefix %q", out.Group.PathPrefix)
	}
}

// TestEveryRouteBehindTheUIChecks runs every route through the handler of
// the UI listener with real sign-in: the host, the cross-origin check, the
// sign-in and the content type guard each route.
func TestEveryRouteBehindTheUIChecks(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	id := e.writeRequests(w, "GET / HTTP/1.1\r\n\r\n")[0]
	throttle := auth.NewThrottle(1000, time.Second, 10, time.Now)
	basic := auth.NewBasic("admin", "correct horse battery", throttle, nil, slog.New(slog.DiscardHandler))
	h := ui.Handler(ui.Options{Hosts: []string{"localhost"}, SignIn: basic.Middleware, API: e.h})

	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/groups"},
		{http.MethodPost, "/api/groups"},
		{http.MethodGet, fmt.Sprintf("/api/groups/%d", g.ID)},
		{http.MethodPut, fmt.Sprintf("/api/groups/%d", g.ID)},
		{http.MethodPut, "/api/groups/order"},
		{http.MethodPost, fmt.Sprintf("/api/groups/%d/start", g.ID)},
		{http.MethodPost, fmt.Sprintf("/api/groups/%d/stop", g.ID)},
		{http.MethodPost, "/api/groups/start-all"},
		{http.MethodPost, "/api/groups/stop-all"},
		{http.MethodGet, "/api/requests"},
		{http.MethodGet, fmt.Sprintf("/api/requests/%d", id)},
		{http.MethodGet, fmt.Sprintf("/api/requests/%d/body", id)},
		{http.MethodGet, fmt.Sprintf("/api/requests/%d/matches?q=get", id)},
		{http.MethodGet, fmt.Sprintf("/api/requests/%d/raw", id)},
		{http.MethodGet, fmt.Sprintf("/api/requests/%d/har", id)},
		{http.MethodGet, "/api/requests?q=get&finding=xss"},
		{http.MethodGet, "/api/status"},
		{http.MethodGet, "/api/settings"},
		{http.MethodPut, "/api/settings"},
		{http.MethodGet, "/api/requests?ja4=t13d1516h2_8daaf6152771_e5627efa2ab1"},
		{http.MethodGet, "/api/requests?client=192.0.2.1"},
		{http.MethodGet, "/api/nope"},
		// Last, so that the request and the group exist for the others.
		{http.MethodPost, "/api/requests/delete"},
		{http.MethodDelete, fmt.Sprintf("/api/requests/%d", id)},
		{http.MethodDelete, fmt.Sprintf("/api/groups/%d/requests", g.ID)},
		{http.MethodDelete, fmt.Sprintf("/api/groups/%d", g.ID)},
	}
	send := func(method, path, host string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(`{}`))
		r.Host = host
		r.RemoteAddr = "127.0.0.1:4711"
		for i := 0; i+1 < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, r)
		if resp.Header().Get("X-Content-Type-Options") != "nosniff" || resp.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s %s: security headers missing", method, path)
		}
		return resp
	}
	const signedIn = "Basic YWRtaW46Y29ycmVjdCBob3JzZSBiYXR0ZXJ5" // admin:correct horse battery
	const wrongPassword = "Basic YWRtaW46d3Jvbmc="
	for _, rt := range routes {
		unsafe := rt.method != http.MethodGet
		if c := send(rt.method, rt.path, "localhost", "Content-Type", "application/json").Code; c != http.StatusUnauthorized {
			t.Errorf("%s %s without sign-in: %d", rt.method, rt.path, c)
		}
		if c := send(rt.method, rt.path, "localhost", "Authorization", wrongPassword, "Content-Type", "application/json").Code; c != http.StatusUnauthorized {
			t.Errorf("%s %s with a wrong password: %d", rt.method, rt.path, c)
		}
		if c := send(rt.method, rt.path, "evil.example", "Authorization", signedIn, "Content-Type", "application/json").Code; c != http.StatusForbidden {
			t.Errorf("%s %s on another host: %d", rt.method, rt.path, c)
		}
		if unsafe {
			for _, hdr := range [][2]string{{"Sec-Fetch-Site", "cross-site"}, {"Origin", "http://evil.example"}} {
				resp := send(rt.method, rt.path, "localhost", "Authorization", signedIn, "Content-Type", "application/json", hdr[0], hdr[1])
				if resp.Code != http.StatusForbidden {
					t.Errorf("%s %s with %s %s: %d", rt.method, rt.path, hdr[0], hdr[1], resp.Code)
				}
			}
			if c := send(rt.method, rt.path, "localhost", "Authorization", signedIn, "Content-Type", "text/plain").Code; c != http.StatusUnsupportedMediaType {
				t.Errorf("%s %s as text/plain: %d", rt.method, rt.path, c)
			}
		}
		resp := send(rt.method, rt.path, "localhost", "Authorization", signedIn, "Content-Type", "application/json",
			"Sec-Fetch-Site", "same-origin")
		if resp.Code == http.StatusUnauthorized || resp.Code == http.StatusForbidden || resp.Code == http.StatusUnsupportedMediaType ||
			resp.Code == http.StatusInternalServerError {
			t.Errorf("%s %s signed in: %d %s", rt.method, rt.path, resp.Code, resp.Body)
		}
	}
	if c := send(http.MethodGet, "/api/health", "localhost").Code; c != http.StatusOK {
		t.Errorf("health: %d", c)
	}
}

func TestParseID(t *testing.T) {
	for s, want := range map[string]int64{"1": 1, "42": 42, "9007199254740991": 1<<53 - 1} {
		if id, ok := parseID(s); !ok || id != want {
			t.Errorf("parseID(%q) = %d, %v", s, id, ok)
		}
	}
	for _, s := range []string{"", "0", "01", "+1", "-1", " 1", "1 ", "9007199254740992", "9999999999999999", "18446744073709551616", "１"} {
		if id, ok := parseID(s); ok {
			t.Errorf("parseID(%q) = %d", s, id)
		}
	}
}

// TestFailMessages: errors of the store reach a client as fixed sentences;
// only the rules of groups have their own, and they never repeat input.
func TestFailMessages(t *testing.T) {
	a := &api{logger: slog.New(slog.DiscardHandler)}
	for _, tc := range []struct {
		err       error
		status    int
		code, msg string
	}{
		{fmt.Errorf("%w: MARKER", store.ErrInvalid), http.StatusBadRequest, "invalid", "invalid value"},
		{fmt.Errorf("%w: UNIQUE constraint failed: MARKER", store.ErrConflict), http.StatusConflict, "conflict", "fixed"},
		{fmt.Errorf("%w: MARKER", store.ErrNotFound), http.StatusNotFound, "not_found", "not found"},
		{errors.New("disk I/O error MARKER"), http.StatusInternalServerError, "internal", "internal error"},
	} {
		w := httptest.NewRecorder()
		a.fail(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/x", nil), tc.err, "fixed")
		var out errorBody
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != tc.status ||
			out.Error.Code != tc.code || out.Error.Message != tc.msg {
			t.Errorf("%v: %d %s", tc.err, w.Code, w.Body)
		}
	}
}

func TestDetailFindings(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	secret := base64.StdEncoding.EncodeToString([]byte("run ${jndi:ldap://x.example/a}"))
	head := "POST /a HTTP/1.1\r\nUser-Agent: sqlmap/1.8\r\nX-Data: " + secret + "\r\nTransfer-Encoding: chunked\r\n\r\n"
	body := "5\r\n<scri\r\n3\r\npt>\r\n0\r\n\r\n"
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{
		request(w, []byte(head), []byte(body)),
		request(w, []byte("GET /a HTTP/1.1\r\nHost: h\r\n\r\n"), nil),
	}})
	if err != nil {
		t.Fatal(err)
	}
	d, raw := e.detail(ids[0])
	var got []string
	for _, f := range d.Findings {
		got = append(got, f.Code+"@"+f.In)
	}
	if want := "scanner_user_agent@head base64@head log4shell@decoded xss@body_decoded"; strings.Join(got, " ") != want {
		t.Fatalf("findings %v, want %s", got, want)
	}
	if f := d.Findings[0]; at(d.Head, f.Range) != "sqlmap" || f.Variant != "sqlmap" || f.Parent != nil || f.Decoded != nil {
		t.Errorf("scanner %+v", f)
	}
	if f := d.Findings[1]; at(d.Head, f.Range) != secret || string(f.Decoded) != "run ${jndi:ldap://x.example/a}" || f.DecodedSize != 30 || f.Truncated {
		t.Errorf("base64 %+v", f)
	}
	if f := d.Findings[2]; f.Parent == nil || *f.Parent != 1 || string(d.Findings[1].Decoded[f.Range[0]:f.Range[1]]) != "${jndi:ldap://x.example/a}" {
		t.Errorf("child %+v", f)
	}
	// The chunked body is analyzed decoded, where the marker is whole.
	if f := d.Findings[3]; *f.Range != (span{0, 7}) {
		t.Errorf("body %+v", f)
	}
	if !strings.Contains(raw, `"parent":1`) || !strings.Contains(raw, `"decoded":"cnVuICR7am5kaTpsZGFwOi8veC5leGFtcGxlL2F9"`) {
		t.Errorf("JSON %s", raw)
	}
	if _, raw := e.detail(ids[1]); !strings.Contains(raw, `"findings":[],"findings_dropped":0`) {
		t.Errorf("no findings: %s", raw)
	}
	ids, err = e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{
		request(w, []byte("POST /a HTTP/1.1\r\n\r\n"), []byte(strings.Repeat("../", analysis.MaxFindings+7))),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := e.detail(ids[0]); len(d.Findings) != analysis.MaxFindings || d.FindingsDropped != 7 {
		t.Errorf("%d findings, %d dropped", len(d.Findings), d.FindingsDropped)
	}
}

func TestFindingWithoutPlace(t *testing.T) {
	// A failed analysis has no place in the bytes: no range, no parent.
	b, err := json.Marshal(findingOf(analysis.Finding{Code: analysis.CodeFailed, In: analysis.InNone, Parent: -1}), marshalOptions)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"code":"analysis_failed","range":null,"parent":null,"decoded":null,"decoded_size":0,"truncated":false}`; string(b) != want {
		t.Errorf("%s, want %s", b, want)
	}
}

func TestAnomalyRangesBounded(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	body := []byte(strings.Repeat("1;e\r\na\r\n", maxRanges+50) + "0\r\n" + strings.Repeat("T: 1\r\n", maxRanges+1) + "\r\n")
	head := "POST / HTTP/1.1\n" + strings.Repeat("A\n", maxRanges+2) + "Transfer-Encoding: chunked\r\n\r\n"
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{request(w, []byte(head), body)}})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.detail(ids[0])
	for _, a := range d.Anomalies {
		if len(a.Ranges) > maxRanges {
			t.Errorf("%s: %d ranges", a.Code, len(a.Ranges))
		}
	}
	codes := map[string]int{}
	for _, a := range d.Anomalies {
		codes[a.Code] = a.Count
	}
	if codes["chunk_extension"] != maxRanges+50 || codes["chunked_trailer_fields"] != maxRanges+1 ||
		codes["field_without_colon"] != maxRanges+2 || codes["bare_lf"] != maxRanges+3 {
		t.Errorf("counts %v", codes)
	}
}

// TestHTTP10IgnoresTransferEncoding: net/http frames the body of an HTTP/1.0
// request by Content-Length even with Transfer-Encoding, and so does the
// detail; the field is shown as an anomaly.
func TestHTTP10IgnoresTransferEncoding(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{
		request(w, []byte("GET / HTTP/1.0\r\nTransfer-Encoding: chunked\r\nContent-Length: 5\r\n\r\n"), []byte("hello")),
		request(w, []byte("GET / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"), []byte("5\nhello\n0\n\n")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.detail(ids[0])
	codes := map[string]anomalyJSON{}
	for _, a := range d.Anomalies {
		codes[a.Code] = a
	}
	if d.Body.Framing != framingContentLength || d.Body.Decode != nil || codes["transfer_encoding_ignored"].Count != 1 ||
		codes["chunked_malformed"].Count != 0 {
		t.Errorf("HTTP/1.0 body %+v, anomalies %+v", d.Body, d.Anomalies)
	}
	e.wantError(http.StatusConflict, "conflict", http.MethodGet, fmt.Sprintf("/api/requests/%d/body/decoded", ids[0]), "")

	// Line feeds alone in the framing of a chunked body are an anomaly
	// of the body.
	d, _ = e.detail(ids[1])
	var bare *anomalyJSON
	for i := range d.Anomalies {
		if d.Anomalies[i].Code == "bare_lf" {
			bare = &d.Anomalies[i]
		}
	}
	if bare == nil || bare.In != "body" || bare.Count != 4 || len(bare.Ranges) != 4 || bare.Ranges[0] != (span{1, 2}) {
		t.Errorf("bare LF in the body: %+v", d.Anomalies)
	}
}

func TestExtensionsCountedBeyondChunkList(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	body := []byte(strings.Repeat("1;x\r\na\r\n", rawhttp.MaxChunks+10) + "0\r\n\r\n")
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{
		request(w, []byte("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"), body),
	}})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.detail(ids[0])
	for _, a := range d.Anomalies {
		if a.Code == "chunk_extension" && (a.Count != rawhttp.MaxChunks+10 || len(a.Ranges) != maxRanges) {
			t.Errorf("extensions %d, ranges %d", a.Count, len(a.Ranges))
		}
	}
	if d.Body.ChunksDropped != 11 {
		t.Errorf("chunks dropped %d", d.Body.ChunksDropped)
	}
}

// TestLargestGroupWithEscapes: a client that escapes every non-ASCII
// character still fits the largest valid group into the body limit.
func TestLargestGroupWithEscapes(t *testing.T) {
	e := newEnv(t)
	// Two-byte characters grow most: six bytes of "\u00e9" for two.
	value := strings.Repeat(`\u00e9`, group.MaxHeaderValueBytes/2)
	headers := make([]string, group.MaxResponseHeaders)
	for i := range headers {
		headers[i] = fmt.Sprintf(`{"name":"X-%s","value":"%s"}`, strings.Repeat("n", group.MaxHeaderNameBytes-5), value)
	}
	body := fmt.Sprintf(`{"path_prefix":"/%s","host":"%s","limit":1,"response":{"responder":"static","status":200,"headers":[%s],"body":"%s"}}`,
		strings.Repeat(`\u00e9`, (group.MaxPrefixBytes-1)/2), strings.Repeat("h", group.MaxHostBytes),
		strings.Join(headers, ","), base64.StdEncoding.EncodeToString(make([]byte, group.MaxResponseBodyBytes)))
	if len(body) > MaxBodyBytes {
		t.Fatalf("largest group has %d bytes", len(body))
	}
	resp := e.do(http.MethodPost, "/api/groups", body)
	// The host is too long for a name of letters only once the port is
	// counted; any answer but 413 shows that the body was read.
	if resp.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("largest group refused: %s", resp.Body)
	}
}

func TestDownloadErrorsAreJSON(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{
		request(w, []byte("POST / HTTP/1.1\r\nContent-Length: 10\r\n\r\n"), []byte("0123456789")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("/api/requests/%d/body", ids[0]), nil)
	r.Header.Set("Range", "bytes=999999-")
	resp := httptest.NewRecorder()
	e.h.ServeHTTP(resp, r)
	var out errorBody
	if resp.Code != http.StatusRequestedRangeNotSatisfiable || resp.Header().Get("Content-Type") != "application/json" ||
		json.Unmarshal(resp.Body.Bytes(), &out) != nil || out.Error.Code != "range_not_satisfiable" ||
		resp.Header().Get("Content-Disposition") != "" {
		t.Errorf("unsatisfiable range: %d %v %s", resp.Code, resp.Header(), resp.Body)
	}
}

func TestTLSDetails(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	overTLS := request(w, []byte("GET / HTTP/1.1\r\nHost: shop.example\r\n\r\n"), nil)
	overTLS.TLS = &store.TLS{Version: 0x0301, CipherSuite: 0x000a, ServerName: []byte("<b>\x00\xff")}
	overTLS.ALPN = [][]byte{[]byte("h2"), []byte("\x1b[31m")}
	plain := request(w, []byte("GET / HTTP/1.1\r\n\r\n"), nil)
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{overTLS, plain}})
	if err != nil {
		t.Fatal(err)
	}

	d, raw := e.detail(ids[0])
	got := d.Request.TLS
	if got == nil || got.Version != 0x0301 || got.VersionName != "TLS 1.0" || got.CipherSuite != 0x000a ||
		got.CipherSuiteName != "TLS_RSA_WITH_3DES_EDE_CBC_SHA" || string(got.ServerName) != "<b>\x00\xff" {
		t.Errorf("tls = %+v", got)
	}
	if len(d.ALPN) != 2 || string(d.ALPN[1]) != "\x1b[31m" {
		t.Errorf("alpn = %q", d.ALPN)
	}
	// Captured bytes travel as Base64, never as text.
	if strings.Contains(raw, "<b>") || strings.Contains(raw, "\\u001b") {
		t.Errorf("captured bytes as text in %s", raw)
	}
	if d.Export.Curl.Command == nil || !strings.Contains(string(d.Export.Curl.Command), "'https://shop.example/'") ||
		!slices.Contains(d.Export.Curl.Notes, "server_name") {
		t.Errorf("curl over TLS: %s %v", d.Export.Curl.Command, d.Export.Curl.Notes)
	}

	d, raw = e.detail(ids[1])
	if d.Request.TLS != nil || d.ALPN != nil || !strings.Contains(raw, `"tls":null`) || !strings.Contains(raw, `"alpn":null`) {
		t.Errorf("plain request: tls %+v, alpn %q", d.Request.TLS, d.ALPN)
	}

	var page struct {
		Requests []summaryJSON `json:"requests"`
	}
	e.want(http.StatusOK, http.MethodGet, "/api/requests", "", &page)
	if len(page.Requests) != 2 || page.Requests[1].TLS == nil || page.Requests[0].TLS != nil {
		t.Errorf("list %+v", page.Requests)
	}
}

func TestClientAndProxy(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	direct := request(w, []byte("GET / HTTP/1.1\r\nX-Forwarded-For: 203.0.113.9\r\n\r\n"), nil)
	direct.ClientAddr = "192.0.2.1"
	believed := request(w, []byte("GET / HTTP/1.1\r\nForwarded: for=\"[2001:db8::17]\";proto=https\r\n\r\n"), nil)
	believed.PeerAddr, believed.ClientAddr = "10.0.0.5:4711", "2001:db8::17"
	believed.Proxy = &store.Proxy{Header: "forwarded", Proto: "https"}
	hidden := request(w, []byte("GET / HTTP/1.1\r\nForwarded: for=unknown\r\n\r\n"), nil)
	hidden.PeerAddr = "10.0.0.5:4712"
	hidden.Proxy = &store.Proxy{Header: "forwarded", Problem: "hidden"}
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{direct, believed, hidden}})
	if err != nil {
		t.Fatal(err)
	}

	d, raw := e.detail(ids[0])
	if d.Request.ClientAddr == nil || *d.Request.ClientAddr != "192.0.2.1" || d.Request.Proxy != nil || !strings.Contains(raw, `"proxy":null`) {
		t.Errorf("direct: client %v proxy %+v", d.Request.ClientAddr, d.Request.Proxy)
	}
	d, _ = e.detail(ids[1])
	if p := d.Request.Proxy; p == nil || p.Header != "forwarded" || p.Problem != nil || p.Proto == nil || *p.Proto != "https" ||
		p.Host != nil || *d.Request.ClientAddr != "2001:db8::17" {
		t.Errorf("believed: client %v proxy %+v", d.Request.ClientAddr, p)
	}
	if !slices.Contains(d.Export.Curl.Notes, "proxy_scheme") {
		t.Errorf("curl notes %v", d.Export.Curl.Notes)
	}
	d, raw = e.detail(ids[2])
	if p := d.Request.Proxy; p == nil || p.Problem == nil || *p.Problem != "hidden" || d.Request.ClientAddr != nil ||
		!strings.Contains(raw, `"client_addr":null`) {
		t.Errorf("hidden: client %v proxy %+v", d.Request.ClientAddr, p)
	}

	for query, want := range map[string][]int64{
		"client=192.0.2.1":                     {ids[0]},
		"client=2001:DB8:0::17":                {ids[1]},
		"client=%3A%3Affff%3A192.0.2.1":        {ids[0]},
		"client=10.0.0.5":                      {},
		"client=192.0.2.1&group=" + itoa(g.ID): {ids[0]},
	} {
		if got := e.listIDs(query); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
	for _, q := range []string{"client=", "client=example.com", "client=fe80::1%25eth0", "client=192.0.2.1/32", "client=1&client=2"} {
		e.wantError(http.StatusBadRequest, "invalid", http.MethodGet, "/api/requests?"+q, "")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
