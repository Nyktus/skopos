// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"errors"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/store"
)

func TestNormalizePrefix(t *testing.T) {
	t.Parallel()
	valid := map[string]string{
		"/":         "/",
		"/test":     "/test",
		"/test/":    "/test",
		"/a/b":      "/a/b",
		"/a b":      "/a b",
		"/äö":       "/äö",
		"/a.b/..c":  "/a.b/..c",
		"/TEST":     "/TEST",
		"/test/...": "/test/...",
		"/" + strings.Repeat("a", MaxPrefixBytes-1): "/" + strings.Repeat("a", MaxPrefixBytes-1),
	}
	for in, want := range valid {
		got, err := NormalizePrefix(in)
		if err != nil || got != want {
			t.Errorf("NormalizePrefix(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	invalid := []string{
		"", "test", " /test", "/a?b", "/a#b", "/a%41", "//", "/a//b", "/test//",
		"/.", "/..", "/a/./b", "/a/../b", "/a/..", "/a\x00", "/a\x1b[31m", "/a\x7f", "/a\u0085",
		// Format characters: bidirectional controls, zero-width characters.
		"/a\u202e", "/a\u200b", "/\ufeffa", "/a\u2066b",
		"/\xff", "/" + strings.Repeat("a", MaxPrefixBytes),
	}
	for _, in := range invalid {
		if got, err := NormalizePrefix(in); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("NormalizePrefix(%q) = %q, %v; want ErrInvalid", in, got, err)
		}
	}
}

func TestNormalizeHost(t *testing.T) {
	t.Parallel()
	valid := map[string]string{
		"":                   "",
		"example.com":        "example.com",
		"Example.COM":        "example.com",
		"example.com:80":     "example.com",
		"example.com:8080":   "example.com:8080",
		"example.com:443":    "example.com",
		"[2001:db8::1]:443":  "[2001:db8::1]",
		"example.com:4430":   "example.com:4430",
		"example.com.":       "example.com.",
		"a_b-c.example":      "a_b-c.example",
		"192.0.2.1":          "192.0.2.1",
		"192.0.2.1:80":       "192.0.2.1",
		"[2001:DB8::1]":      "[2001:db8::1]",
		"[2001:db8::1]:80":   "[2001:db8::1]",
		"[2001:db8::1]:9000": "[2001:db8::1]:9000",
		"localhost:65535":    "localhost:65535",
	}
	for in, want := range valid {
		got, err := NormalizeHost(in)
		if err != nil || got != want {
			t.Errorf("NormalizeHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	invalid := []string{
		":80", "example.com:", "example.com:0", "example.com:65536", "example.com:080", "example.com:+80",
		"example.com:80:80", "exa mple", "exa/mple", "exämple", "a\x00", "[::1", "[::1]x", "[192.0.2.1]",
		"[fe80::1%25eth0]", "[zz]", "user@example.com",
		// Unicode case folding must not turn these into ASCII.
		"\u212aample.com", "\u0130nfo.example", strings.Repeat("a", MaxHostBytes+1),
	}
	for _, in := range invalid {
		if got, err := NormalizeHost(in); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("NormalizeHost(%q) = %q, %v; want ErrInvalid", in, got, err)
		}
	}
}

func spec(prefix string) store.GroupSpec {
	return store.GroupSpec{
		PathPrefix: prefix, Limit: 25,
		Response: store.Response{Responder: store.ResponderStatic, Status: 200},
	}
}

func TestCheckSpec(t *testing.T) {
	t.Parallel()
	in := spec("/hook/")
	in.Host = "API.example:80"
	got, err := CheckSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.PathPrefix != "/hook" || got.Host != "api.example" {
		t.Errorf("CheckSpec = %q %q", got.PathPrefix, got.Host)
	}

	for name, mutate := range map[string]func(*store.GroupSpec){
		"prefix":   func(s *store.GroupSpec) { s.PathPrefix = "/a/../b" },
		"host":     func(s *store.GroupSpec) { s.Host = "a b" },
		"limit":    func(s *store.GroupSpec) { s.Limit = 0 },
		"response": func(s *store.GroupSpec) { s.Response.Headers = []store.Header{{Name: "Connection", Value: "close"}} },
	} {
		s := spec("/x")
		mutate(&s)
		if _, err := CheckSpec(s); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: error %v, want ErrInvalid", name, err)
		}
	}
}
