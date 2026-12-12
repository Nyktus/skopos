// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package ui serves the web UI and its API. It never runs on the capture
// listener.
package ui

import (
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// contentSecurityPolicy allows the UI to load its own scripts, styles and
// data only. No inline code, no framing, no plugins, no <base>.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; " +
	"font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; " +
	"frame-ancestors 'none'; form-action 'self'"

// HealthPath answers without sign-in, so that a container platform can probe
// the process. It reveals nothing but that the process runs.
const HealthPath = "/api/health"

// Options configure the handler of the UI listener.
type Options struct {
	// Hosts are the accepted host names, in lower case and without a port.
	Hosts []string
	// SignIn wraps every route except the health check. Nil means sign-in is
	// disabled, which the configuration allows on loopback only.
	SignIn func(http.Handler) http.Handler
	// API serves every path under /api/ except the health check. Nil
	// answers 404.
	API http.Handler
	// Files are the build of the web UI, with index.html at the root. Nil or
	// a build without index.html answers 404 on every page.
	Files fs.FS
}

// Handler returns the handler of the UI listener. The checks run in this
// order: security headers on every response, the Host header against DNS
// rebinding, the cross-origin check against CSRF, then sign-in.
func Handler(opts Options) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", newPages(opts.Files))
	if opts.API != nil {
		mux.Handle("/api/", opts.API)
	}
	protected := http.Handler(mux)
	if opts.SignIn != nil {
		protected = opts.SignIn(protected)
	}
	routes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == HealthPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			health(w)
			return
		}
		protected.ServeHTTP(w, r)
	})
	cop := http.NewCrossOriginProtection()
	return securityHeaders(hostCheck(opts.Hosts, cop.Handler(routes)))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// hostCheck rejects requests whose Host header names a host that the UI does
// not serve. Without it, a web page could rebind its own name to 127.0.0.1
// and read the UI with the analyst's browser.
func hostCheck(hosts []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(hosts, hostName(r.Host)) {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostName returns the host of a Host header in lower case, without the port
// and IPv6 brackets, and with IP addresses in canonical form.
func hostName(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	} else if strings.HasPrefix(hostport, "[") && strings.HasSuffix(hostport, "]") {
		host = hostport[1 : len(hostport)-1]
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		// A zone stays part of the string, and no accepted host has one.
		return ip.String()
	}
	return strings.ToLower(host)
}

func health(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("{\"status\":\"ok\"}\n"))
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "404 page not found", http.StatusNotFound)
}
