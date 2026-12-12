// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"io/fs"
	"net/http"
	"strconv"
	"testing"
	"testing/fstest"
)

const testIndex = "<!doctype html><title>Skopos</title>"

func testBuild() fs.FS {
	return fstest.MapFS{
		"index.html":       {Data: []byte(testIndex)},
		".gitkeep":         {},
		"assets/app-1.js":  {Data: []byte("console.log(1)")},
		"assets/app-1.css": {Data: []byte("p{}")},
		"assets/.hidden":   {Data: []byte("secret")},
		"assets/app-1.map": {Data: []byte("{}")},
		".git/config":      {Data: []byte("secret")},
		"robots.txt":       {Data: []byte("User-agent: *")},
	}
}

func signedIn(method, target string) *http.Request {
	return newRequest(method, target, "localhost:9090", "X-Test-Signed-In", "1")
}

func TestPagesServeTheIndexForRoutes(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn, Files: testBuild()})
	for _, target := range []string{"/", "/groups", "/groups/", "/requests/42", "/requests/abc", "/nowhere/deep/path"} {
		w := serve(h, signedIn(http.MethodGet, target))
		if w.Code != http.StatusOK || w.Body.String() != testIndex {
			t.Errorf("%s: status %d, body %q", target, w.Code, w.Body.String())
			continue
		}
		if got := w.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("%s: content type %q", target, got)
		}
		// The page names the files of the current build and must not stay in
		// a cache after the analyst is gone.
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: cache control %q", target, got)
		}
		if w.Header().Get("Content-Security-Policy") != contentSecurityPolicy {
			t.Errorf("%s: no content security policy", target)
		}
	}
}

func TestPagesServeFilesOfTheBuild(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn, Files: testBuild()})
	tests := map[string]struct{ typ, cache string }{
		"/assets/app-1.js":  {"text/javascript; charset=utf-8", "private, max-age=31536000, immutable"},
		"/assets/app-1.css": {"text/css; charset=utf-8", "private, max-age=31536000, immutable"},
		"/assets/app-1.map": {"application/octet-stream", "private, max-age=31536000, immutable"},
		"/robots.txt":       {"application/octet-stream", "no-store"},
	}
	for target, want := range tests {
		w := serve(h, signedIn(http.MethodGet, target))
		if w.Code != http.StatusOK {
			t.Errorf("%s: status %d", target, w.Code)
			continue
		}
		if got := w.Header().Get("Content-Type"); got != want.typ {
			t.Errorf("%s: content type %q, want %q", target, got, want.typ)
		}
		if got := w.Header().Get("Cache-Control"); got != want.cache {
			t.Errorf("%s: cache control %q, want %q", target, got, want.cache)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", target)
		}
	}
}

func TestPagesAnswerNotFound(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn, Files: testBuild()})
	for name, target := range map[string]string{
		"missing asset":       "/assets/app-2.js",
		"missing file":        "/favicon.ico",
		"index by name":       "/index.html",
		"placeholder":         "/.gitkeep",
		"hidden file":         "/assets/.hidden",
		"hidden directory":    "/.git/config",
		"escaped dot segment": "/assets/%2e%2e/index.html",
		"escaped slash":       "/assets/..%2f.git/config",
		"escaped traversal":   "/%2e%2e/%2e%2e/etc/passwd",
		"api without handler": "/api/groups",
		"api root":            "/api",
	} {
		w := serve(h, signedIn(http.MethodGet, target))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s (%s): status %d, body %q", name, target, w.Code, w.Body.String())
		}
	}
}

func TestPagesAllowOnlyGetAndHead(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn, Files: testBuild()})
	w := serve(h, signedIn(http.MethodPost, "/groups"))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST: status %d, Allow %q", w.Code, w.Header().Get("Allow"))
	}
	w = serve(h, signedIn(http.MethodHead, "/"))
	if w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(testIndex)) {
		t.Errorf("HEAD: status %d, body %d bytes, length %q", w.Code, w.Body.Len(), w.Header().Get("Content-Length"))
	}
}

func TestPagesRequireSignIn(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn, Files: testBuild()})
	for _, target := range []string{"/", "/groups", "/assets/app-1.js"} {
		if w := serve(h, newRequest(http.MethodGet, target, "localhost:9090")); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without sign-in: status %d", target, w.Code)
		}
	}
}

func TestPagesWithoutBuild(t *testing.T) {
	for name, files := range map[string]fs.FS{
		"nil":         nil,
		"placeholder": fstest.MapFS{".gitkeep": {}},
	} {
		h := Handler(Options{Hosts: testHosts, Files: files})
		w := serve(h, newRequest(http.MethodGet, "/", "localhost:9090"))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d", name, w.Code)
		}
	}
}
