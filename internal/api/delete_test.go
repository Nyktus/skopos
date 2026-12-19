// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/store"
)

// fill creates a running group with n requests.
func (e *env) fill(prefix string, n int) (groupJSON, []int64) {
	e.t.Helper()
	g := e.createGroup(prefix)
	w, err := e.st.StartGroup(e.t.Context(), g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	heads := make([]string, n)
	for i := range heads {
		heads[i] = fmt.Sprintf("GET %s/%d HTTP/1.1\r\n\r\n", prefix, i)
	}
	return g, e.writeRequests(w, heads...)
}

func (e *env) count() int64 {
	e.t.Helper()
	n, err := e.st.CountRequests(e.t.Context(), 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func idList(ids ...int64) string {
	b, _ := json.Marshal(map[string][]int64{"ids": ids})
	return string(b)
}

func TestDeleteRequest(t *testing.T) {
	e := newEnv(t)
	_, ids := e.fill("/a", 3)
	path := "/api/requests/" + itoa(ids[1])
	reloads := e.reloads.Load()
	var out deletedJSON
	e.want(http.StatusOK, http.MethodDelete, path, "", &out)
	if out != (deletedJSON{1, true}) {
		t.Errorf("answer = %+v", out)
	}
	if e.reloads.Load() == reloads {
		t.Error("capture was not told")
	}
	if e.count() != 2 {
		t.Errorf("%d requests left, want 2", e.count())
	}
	e.wantError(http.StatusNotFound, "not_found", http.MethodGet, path, "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodDelete, path, "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodDelete, "/api/requests/0", "")
	e.wantError(http.StatusNotFound, "not_found", http.MethodDelete, "/api/requests/%31", "")
	e.wantError(http.StatusBadRequest, "malformed_json", http.MethodDelete, "/api/requests/"+itoa(ids[0]), `{"all":true}`)
	if e.count() != 2 {
		t.Errorf("%d requests left after refused deletions, want 2", e.count())
	}
}

func TestDeleteSelection(t *testing.T) {
	e := newEnv(t)
	_, ids := e.fill("/a", 4)
	var out deletedJSON
	e.want(http.StatusOK, http.MethodPost, "/api/requests/delete", idList(ids[0], ids[2], 9999), &out)
	if out != (deletedJSON{2, true}) || e.count() != 2 {
		t.Errorf("answer = %+v, %d left", out, e.count())
	}
	// Gone already: nothing to do, and no error.
	e.want(http.StatusOK, http.MethodPost, "/api/requests/delete", idList(ids[0], ids[2]), &out)
	if out.DeletedRequests != 0 {
		t.Errorf("answer = %+v", out)
	}

	tooMany := make([]int64, store.MaxListRequests+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	for what, body := range map[string]string{
		"no member": `{}`, "null": `{"ids":null}`, "none": `{"ids":[]}`, "too many": idList(tooMany...),
		"zero": idList(ids[1], 0), "negative": idList(ids[1], -1), "beyond a browser": idList(ids[1], maxID+1),
	} {
		if msg := e.wantError(http.StatusBadRequest, "invalid", http.MethodPost, "/api/requests/delete", body); msg == "" {
			t.Errorf("%s: no message", what)
		}
	}
	for what, body := range map[string]string{
		"empty": "", "fraction": `{"ids":[1.5]}`, "string": `{"ids":["1"]}`, "unknown member": `{"ids":[1],"group":1}`, "filter": `{"q":"x"}`,
	} {
		e.t.Log(what)
		e.wantError(http.StatusBadRequest, "malformed_json", http.MethodPost, "/api/requests/delete", body)
	}
	if e.count() != 2 {
		t.Errorf("%d requests left after refused deletions, want 2", e.count())
	}
	e.want(http.StatusOK, http.MethodPost, "/api/requests/delete", idList(tooMany[:store.MaxListRequests]...), &out)
	if out.DeletedRequests != 2 || e.count() != 0 {
		t.Errorf("the largest selection = %+v, %d left", out, e.count())
	}
}

func TestEmptyGroup(t *testing.T) {
	e := newEnv(t)
	_, kept := e.fill("/b", 1)
	g, _ := e.fill("/a", 3)
	path := "/api/groups/" + itoa(g.ID)
	var before, after groupJSON
	e.want(http.StatusOK, http.MethodGet, path, "", &before)
	var out deletedJSON
	e.want(http.StatusOK, http.MethodDelete, path+"/requests", "", &out)
	if out != (deletedJSON{3, true}) {
		t.Errorf("answer = %+v", out)
	}
	e.want(http.StatusOK, http.MethodGet, path, "", &after)
	if after.Requests != 0 || !after.Running || after.Window == nil || after.Window.Captured != 3 || *after.Window != *before.Window ||
		after.Position != before.Position {
		t.Errorf("group after = %+v, before %+v", after, before)
	}
	e.want(http.StatusOK, http.MethodGet, "/api/requests/"+itoa(kept[0]), "", nil)
	e.wantError(http.StatusNotFound, "not_found", http.MethodDelete, "/api/groups/999/requests", "")
}

// TestDeletionNeedsJSON: a form of another page cannot delete.
func TestDeletionNeedsJSON(t *testing.T) {
	e := newEnv(t)
	g, ids := e.fill("/a", 2)
	for _, rt := range []struct{ method, path, body string }{
		{http.MethodDelete, "/api/requests/" + itoa(ids[0]), ""},
		{http.MethodPost, "/api/requests/delete", idList(ids...)},
		{http.MethodDelete, "/api/groups/" + itoa(g.ID) + "/requests", ""},
	} {
		for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
			r := httptest.NewRequestWithContext(t.Context(), rt.method, rt.path, strings.NewReader(rt.body))
			if ct != "" {
				r.Header.Set("Content-Type", ct)
			}
			w := httptest.NewRecorder()
			e.h.ServeHTTP(w, r)
			if w.Code != http.StatusUnsupportedMediaType {
				t.Errorf("%s %s as %q: %d", rt.method, rt.path, ct, w.Code)
			}
		}
	}
	if e.count() != 2 {
		t.Errorf("%d requests left, want 2", e.count())
	}
}

func TestDeletionWithStaleCapture(t *testing.T) {
	e := newEnv(t)
	_, ids := e.fill("/a", 1)
	e.failReload.Store(true)
	var out deletedJSON
	e.want(http.StatusOK, http.MethodDelete, "/api/requests/"+itoa(ids[0]), "", &out)
	if out != (deletedJSON{1, false}) || e.count() != 0 {
		t.Errorf("answer = %+v, %d left", out, e.count())
	}
}

// halfStore removes two requests and then fails.
type halfStore struct{ store.Store }

func (halfStore) EmptyGroup(context.Context, int64) (int64, error) { return 2, errors.New("disk full") }

// TestDeletionsAreLogged: by kind and number, also when only a part went,
// and never with a captured byte.
func TestDeletionsAreLogged(t *testing.T) {
	e := newEnv(t)
	g, ids := e.fill("/a", 3)
	var log bytes.Buffer
	handler := func(st store.Store) http.Handler {
		return Handler(Options{
			Store: st, Groups: group.NewService(st, nil), Logger: slog.New(slog.NewJSONHandler(&log, nil)),
			Usage: func(context.Context) (int64, *int64, error) { return 0, nil, nil },
		})
	}
	whole := handler(e.st)
	for _, tc := range []struct {
		h                  http.Handler
		method, path, body string
		status             int
		want               string
	}{
		{whole, http.MethodDelete, "/api/requests/" + itoa(ids[0]), "", 200, `"kind":"request","requests":1,"complete":true`},
		{whole, http.MethodPost, "/api/requests/delete", idList(ids[1], 77), 200, `"kind":"selection","requests":1,"complete":true`},
		{handler(halfStore{e.st}), http.MethodDelete, "/api/groups/" + itoa(g.ID) + "/requests", "", 500, `"kind":"group_emptied","requests":2,"complete":false`},
		{whole, http.MethodDelete, "/api/groups/" + itoa(g.ID) + "/requests", "", 200, `"kind":"group_emptied","requests":1,"complete":true`},
		{whole, http.MethodDelete, "/api/groups/" + itoa(g.ID), "", 200, `"kind":"group","requests":0,"complete":true`},
		{whole, http.MethodDelete, "/api/groups/" + itoa(g.ID), "", 404, ""},
	} {
		log.Reset()
		r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		tc.h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s %s: %d, want %d", tc.method, tc.path, w.Code, tc.status)
		}
		if !strings.Contains(log.String(), tc.want) || tc.want == "" && log.Len() > 0 {
			t.Errorf("%s %s logged %s, want %s", tc.method, tc.path, log.String(), tc.want)
		}
		if strings.Contains(log.String(), "HTTP/1.1") {
			t.Errorf("a captured byte in the log: %s", log.String())
		}
	}
}
