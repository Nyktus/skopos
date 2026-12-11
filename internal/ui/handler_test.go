// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var testHosts = []string{"localhost", "127.0.0.1", "::1", "skopos.example.com"}

// requireSignIn stands in for the Basic authentication: it lets requests
// with the header "X-Test-Signed-In" through.
func requireSignIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Signed-In") == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func newRequest(method, target, host string, headers ...string) *http.Request {
	r := httptest.NewRequestWithContext(context.Background(), method, target, strings.NewReader("{}"))
	r.Host = host
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	return r
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn})
	requests := map[string]*http.Request{
		"health":       newRequest(http.MethodGet, HealthPath, "localhost:9090"),
		"unauthorized": newRequest(http.MethodGet, "/", "localhost:9090"),
		"not found":    newRequest(http.MethodGet, "/x", "localhost:9090", "X-Test-Signed-In", "1"),
		"bad host":     newRequest(http.MethodGet, "/", "evil.example"),
		"cross-origin": newRequest(http.MethodPost, "/", "localhost:9090", "Sec-Fetch-Site", "cross-site"),
	}
	want := map[string]string{
		"Content-Security-Policy":      contentSecurityPolicy,
		"X-Content-Type-Options":       "nosniff",
		"Referrer-Policy":              "no-referrer",
		"X-Frame-Options":              "DENY",
		"Cross-Origin-Opener-Policy":   "same-origin",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cache-Control":                "no-store",
	}
	for name, r := range requests {
		resp := serve(h, r)
		for k, v := range want {
			if got := resp.Header().Get(k); got != v {
				t.Errorf("%s (%d): %s = %q, want %q", name, resp.Code, k, got, v)
			}
		}
	}
	for _, directive := range []string{"default-src 'self'", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'"} {
		if !strings.Contains(contentSecurityPolicy, directive) {
			t.Errorf("CSP lacks %q", directive)
		}
	}
	if strings.Contains(contentSecurityPolicy, "unsafe-") {
		t.Error("CSP allows unsafe sources")
	}
}

func TestHostCheck(t *testing.T) {
	h := Handler(Options{Hosts: testHosts})
	allowed := []string{
		"localhost", "localhost:9090", "LOCALHOST:9090", "127.0.0.1", "127.0.0.1:19090",
		"[::1]:9090", "[::1]", "[0:0::1]:9090", "skopos.example.com", "Skopos.Example.COM:443",
	}
	for _, host := range allowed {
		if resp := serve(h, newRequest(http.MethodGet, "/", host)); resp.Code != http.StatusNotFound {
			t.Errorf("Host %q: status %d, want 404 from the router", host, resp.Code)
		}
	}
	refused := []string{
		"", "evil.example", "localhost.evil.example", "evil.localhost", "127.0.0.2", "localhost.",
		"[::1%25lo0]:9090", "0x7f.0.0.1", "2130706433", "skopos.example.com.evil.example",
		"[::ffff:127.0.0.1]:9090", "localhost:9090:9090",
	}
	for _, host := range refused {
		for _, path := range []string{"/", HealthPath} {
			if resp := serve(h, newRequest(http.MethodGet, path, host)); resp.Code != http.StatusForbidden {
				t.Errorf("Host %q, %s: status %d, want 403", host, path, resp.Code)
			}
		}
	}
}

func TestCrossOriginProtection(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn})
	signedIn := []string{"X-Test-Signed-In", "1"}
	tests := []struct {
		name    string
		method  string
		headers []string
		want    int
	}{
		{"cross-site POST", http.MethodPost, []string{"Sec-Fetch-Site", "cross-site"}, http.StatusForbidden},
		{"same-site POST", http.MethodPost, []string{"Sec-Fetch-Site", "same-site"}, http.StatusForbidden},
		{"foreign Origin DELETE", http.MethodDelete, []string{"Origin", "http://evil.example"}, http.StatusForbidden},
		{"Origin on other port", http.MethodPut, []string{"Origin", "http://localhost:8080"}, http.StatusForbidden},
		{"null Origin PATCH", http.MethodPatch, []string{"Origin", "null"}, http.StatusForbidden},
		{"same-origin POST", http.MethodPost, []string{"Sec-Fetch-Site", "same-origin"}, http.StatusNotFound},
		{"matching Origin POST", http.MethodPost, []string{"Origin", "http://localhost:9090"}, http.StatusNotFound},
		{"no browser headers", http.MethodPost, nil, http.StatusNotFound},
		{"cross-site GET is safe", http.MethodGet, []string{"Sec-Fetch-Site", "cross-site"}, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRequest(tt.method, "/api/groups", "localhost:9090", append(tt.headers, signedIn...)...)
			if resp := serve(h, r); resp.Code != tt.want {
				t.Errorf("status %d, want %d", resp.Code, tt.want)
			}
		})
	}
	// The cross-origin check runs before sign-in: a forged request is
	// refused before credentials are looked at.
	r := newRequest(http.MethodPost, "/", "localhost:9090", "Sec-Fetch-Site", "cross-site")
	if resp := serve(h, r); resp.Code != http.StatusForbidden {
		t.Errorf("forged request without sign-in: status %d, want 403", resp.Code)
	}
}

func TestHealthWithoutSignIn(t *testing.T) {
	h := Handler(Options{Hosts: testHosts, SignIn: requireSignIn})
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		resp := serve(h, newRequest(method, HealthPath, "localhost"))
		if resp.Code != http.StatusOK || resp.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s health: status %d, type %q", method, resp.Code, resp.Header().Get("Content-Type"))
		}
	}
	// Only the exact path and the safe methods skip the sign-in.
	for _, r := range []*http.Request{
		newRequest(http.MethodPost, HealthPath, "localhost"),
		newRequest(http.MethodGet, HealthPath+"/", "localhost"),
		newRequest(http.MethodGet, "/api/Health", "localhost"),
		newRequest(http.MethodGet, "/api/health/../groups", "localhost"),
		newRequest(http.MethodGet, "/", "localhost"),
	} {
		if resp := serve(h, r); resp.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: status %d, want 401", r.Method, r.URL.Path, resp.Code)
		}
	}
}

func TestWithoutSignIn(t *testing.T) {
	h := Handler(Options{Hosts: testHosts})
	if resp := serve(h, newRequest(http.MethodGet, "/", "localhost")); resp.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", resp.Code)
	}
}
