// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseTarget(t *testing.T) {
	t.Parallel()
	const none = "<nil>"
	tests := []struct {
		target, host string
		wantPath     string
		wantHost     string
	}{
		{"/test", "example", "/test", "example"},
		{"/test?a=1", "example", "/test", "example"},
		{"/test?a=%zz", "example", "/test", "example"},
		{"/tes%74", "", "/test", ""},
		{"/test%2Fa", "", "/test/a", ""},
		{"/test%2fa", "", "/test/a", ""},
		{"/test/../x", "", "/test/../x", ""},
		{"/test/%2e%2e/x", "", "/test/../x", ""},
		{"//test", "", "//test", ""},
		{"/a%00b", "", "/a\x00b", ""},
		{"/a%ffb", "", "/a\xffb", ""},
		{"/a#b", "", "/a#b", ""},
		{"/a+b", "", "/a+b", ""},
		// An invalid escape: the path as it arrived, also its valid escapes.
		{"/%74est/%zz", "", "/%74est/%zz", ""},
		{"/test%", "", "/test%", ""},
		{"/test%4", "", "/test%4", ""},
		{"/", "", "/", ""},
		{"/x", "Example.COM:80", "/x", "example.com"},
		{"/x", "example.com:8080", "/x", "example.com:8080"},
		{"/x", "example.com.", "/x", "example.com."},
		{"/x", "[::1]:80", "/x", "[::1]"},
		{"/x", "::80", "/x", "::80"},
		{"/x", ":80", "/x", ":80"},
		{"/x", "ÄÖ", "/x", "ÄÖ"},
		// Absolute form: the host of the target counts.
		{"http://Target.example/test", "header.example", "/test", "target.example"},
		{"HTTPS://target.example:80/a%2Fb?q", "header.example", "/a/b", "target.example:80"},
		{"HTTPS://target.example:443/a%2Fb?q", "header.example", "/a/b", "target.example"},
		{"http://user:pw@target.example/x", "h", "/x", "target.example"},
		{"http://target.example", "h", "/", "target.example"},
		{"http://target.example?x=1", "h", "/", "target.example"},
		{"http:///x", "h", "/x", ""},
		// No path: only a group on "/" takes these.
		{"*", "example", none, "example"},
		{"example.com:443", "example.com:443", none, "example.com:443"},
		{"", "", none, ""},
		{"test", "", none, ""},
		{"ftp://x/y", "", none, ""},
		{"http:/x", "h", none, "h"},
	}
	for _, tc := range tests {
		path, host := ParseTarget([]byte(tc.target), []byte(tc.host), HTTP)
		gotPath := string(path)
		if path == nil {
			gotPath = none
		}
		if gotPath != tc.wantPath || string(host) != tc.wantHost {
			t.Errorf("ParseTarget(%q, %q) = %q, %q; want %q, %q",
				tc.target, tc.host, gotPath, host, tc.wantPath, tc.wantHost)
		}
	}
}

func TestParseTargetDefaultPort(t *testing.T) {
	t.Parallel()
	tests := []struct {
		target, host string
		scheme       Scheme
		wantHost     string
	}{
		{"/x", "example.com:80", HTTP, "example.com"},
		{"/x", "example.com:443", HTTP, "example.com:443"},
		{"/x", "example.com:443", HTTPS, "example.com"},
		{"/x", "example.com:80", HTTPS, "example.com:80"},
		{"/x", "[::1]:443", HTTPS, "[::1]"},
		{"/x", "::443", HTTPS, "::443"},
		{"*", "Example.com:443", HTTPS, "example.com"},
		// The absolute form brings its own scheme, whatever the listener.
		{"http://t.example:80/x", "h", HTTPS, "t.example"},
		{"http://t.example:443/x", "h", HTTPS, "t.example:443"},
		{"https://t.example:443/x", "h", HTTP, "t.example"},
	}
	for _, tc := range tests {
		_, host := ParseTarget([]byte(tc.target), []byte(tc.host), tc.scheme)
		if string(host) != tc.wantHost {
			t.Errorf("ParseTarget(%q, %q, %s) host = %q, want %q", tc.target, tc.host, tc.scheme, host, tc.wantHost)
		}
	}
}

func TestParseTargetDoesNotAlias(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"/abc", "/%zz", "http://H/abc"} {
		in := []byte(target)
		host := []byte("H")
		path, h := ParseTarget(in, host, HTTP)
		path[0], h[0] = 'X', 'X'
		if string(in) != target || string(host) != "H" {
			t.Errorf("ParseTarget(%q) returned slices of its input", target)
		}
	}
}

func TestMatches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		prefix, groupHost, path, host string
		noPath                        bool
		want                          bool
	}{
		// Segment boundary.
		{prefix: "/test", path: "/test", want: true},
		{prefix: "/test", path: "/test/", want: true},
		{prefix: "/test", path: "/test/a", want: true},
		{prefix: "/test", path: "/test/../x", want: true},
		{prefix: "/test", path: "/testx", want: false},
		{prefix: "/test", path: "/tes", want: false},
		{prefix: "/test", path: "/TEST", want: false},
		{prefix: "/test", path: "//test", want: false},
		{prefix: "/test", path: "/x/test", want: false},
		{prefix: "/a/b", path: "/a/b/c", want: true},
		{prefix: "/a/b", path: "/a/bc", want: false},
		{prefix: "/a/b", path: "/a", want: false},
		{prefix: "/test", noPath: true, want: false},
		// "/" takes everything, also a request without a path.
		{prefix: "/", path: "/anything", want: true},
		{prefix: "/", path: "//x", want: true},
		{prefix: "/", noPath: true, want: true},
		// Host.
		{prefix: "/", groupHost: "a.example", path: "/", host: "a.example", want: true},
		{prefix: "/", groupHost: "a.example", path: "/", host: "b.example", want: false},
		{prefix: "/", groupHost: "a.example", path: "/", host: "", want: false},
		{prefix: "/", groupHost: "a.example", path: "/", host: "a.example.", want: false},
		{prefix: "/x", groupHost: "a.example", path: "/x/y", host: "a.example", want: true},
		{prefix: "/x", groupHost: "a.example", path: "/y", host: "a.example", want: false},
	}
	for _, tc := range tests {
		var path []byte
		if !tc.noPath {
			path = []byte(tc.path)
		}
		if got := matches(tc.prefix, tc.groupHost, path, []byte(tc.host)); got != tc.want {
			t.Errorf("matches(%q, %q, %q, %q) = %v, want %v", tc.prefix, tc.groupHost, path, tc.host, got, tc.want)
		}
	}
}

// TestMatchesDoesNotAllocate guards the cost of a check that runs for every
// group on every request.
func TestMatchesDoesNotAllocate(t *testing.T) {
	prefix := "/" + strings.Repeat("segment/", 20) + "end"
	path := []byte(prefix + "/x")
	allocs := testing.AllocsPerRun(100, func() {
		if !matches(prefix, "", path, nil) {
			t.Fatal("no match")
		}
	})
	if allocs != 0 {
		t.Errorf("matches allocates %v times per call", allocs)
	}
}

func FuzzParseTarget(f *testing.F) {
	for _, s := range []string{"/test", "/%74est?x", "http://h:80/a%2Fb", "*", "/%zz", "/a\x00", "HTTPS://u@h"} {
		f.Add([]byte(s), []byte("Example:80"), false)
	}
	f.Fuzz(func(t *testing.T, target, host []byte, secure bool) {
		scheme := HTTP
		if secure {
			scheme = HTTPS
		}
		path, h := ParseTarget(target, host, scheme)
		if path != nil && len(path) == 0 {
			t.Fatalf("empty, non-nil path for %q", target)
		}
		if len(path) > len(target) || len(h) > max(len(host), len(target)) {
			t.Fatalf("result longer than input: %q %q for %q %q", path, h, target, host)
		}
		if path != nil && path[0] != '/' {
			t.Fatalf("path %q does not start with / for %q", path, target)
		}
		if bytes.ContainsAny(h, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			t.Fatalf("host %q not in lower case", h)
		}
		// A group on "/" takes every request.
		if !matches("/", "", path, h) {
			t.Fatalf("catch-all does not match %q", target)
		}
	})
}
