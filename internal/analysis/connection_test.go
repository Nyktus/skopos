// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"crypto/tls"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestTLSFindings(t *testing.T) {
	for _, tc := range []struct {
		version, suite uint16
		want           string
	}{
		{tls.VersionTLS13, tls.TLS_AES_128_GCM_SHA256, ""},
		{tls.VersionTLS12, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, ""},
		{tls.VersionTLS12, tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA, "tls_weak_cipher/cbc"},
		{tls.VersionTLS12, tls.TLS_RSA_WITH_AES_128_GCM_SHA256, "tls_weak_cipher/rsa_kex"},
		// The worst reason is the variant: RSA, 3DES and CBC at once.
		{tls.VersionTLS12, tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA, "tls_weak_cipher/3des"},
		{tls.VersionTLS12, tls.TLS_ECDHE_RSA_WITH_RC4_128_SHA, "tls_weak_cipher/rc4"},
		{tls.VersionTLS11, tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA, "tls_old_version/tls1_1 tls_weak_cipher/cbc"},
		{tls.VersionTLS10, tls.TLS_RSA_WITH_RC4_128_SHA, "tls_old_version/tls1_0 tls_weak_cipher/rc4"},
		// Values that are no version or suite Go knows are not reported.
		{0x0300, 0xffff, ""},
		{0, 0, ""},
	} {
		r := Analyze(Input{Head: []byte(req("/")), TLS: &TLS{Version: tc.version, CipherSuite: tc.suite}})
		if got := codes(r); got != tc.want {
			t.Errorf("%#04x %#04x: %q, want %q", tc.version, tc.suite, got, tc.want)
		}
		for _, f := range r.Findings {
			if f.In != InNone || f.Start != 0 || f.End != 0 {
				t.Errorf("finding %+v has a place", f)
			}
		}
	}
	if r := Analyze(Input{Head: []byte(req("/"))}); len(r.Findings) != 0 {
		t.Errorf("plain HTTP: %s", codes(r))
	}
}

// TestCipherSuitesAreClassified fails when a new version of Go knows a suite
// that the table does not place, and checks each entry against its name.
func TestCipherSuitesAreClassified(t *testing.T) {
	known := map[uint16]string{}
	for _, s := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
		known[s.ID] = s.Name
		v, ok := cipherWeakness[s.ID]
		if !ok {
			t.Errorf("%s is not classified", s.Name)
			continue
		}
		if want := weaknessByName(s.Name); v != want {
			t.Errorf("%s: %q, but its name says %q", s.Name, v, want)
		}
	}
	for id := range cipherWeakness {
		if _, ok := known[id]; !ok {
			t.Errorf("%#04x is not a suite of crypto/tls", id)
		}
	}
	// Every suite Go calls insecure is weak here.
	for _, s := range tls.InsecureCipherSuites() {
		if cipherWeakness[s.ID] == "" {
			t.Errorf("%s is insecure for Go but not weak here", s.Name)
		}
	}
}

func weaknessByName(name string) string {
	switch {
	case strings.Contains(name, "_RC4_"):
		return "rc4"
	case strings.Contains(name, "_3DES_"):
		return "3des"
	case strings.HasPrefix(name, "TLS_RSA_"):
		return "rsa_kex"
	case strings.Contains(name, "_CBC_"):
		return "cbc"
	}
	return ""
}

func TestHeaderSpoofing(t *testing.T) {
	head := req("/",
		"X-Original-URL: /admin",
		"x-http-method-override: DELETE",
		"X-Forwarded-For: 203.0.113.9",
		"forwarded: for=198.51.100.1",
		"True-Client-IP: 192.0.2.7",
		"X-Forwarded-For : 1.2.3.4",
		"X-Original-URLs: /no",
		"X-Other: 1",
	)
	r := Analyze(Input{Head: []byte(head)})
	want := "override_header/x-original-url override_header/x-http-method-override " +
		"forwarding_untrusted/x-forwarded-for forwarding_untrusted/forwarded forwarding_untrusted/true-client-ip"
	if got := codes(r); got != want {
		t.Errorf("untrusted peer: %s", got)
	}
	f := r.Findings[0]
	if got := head[f.Start:f.End]; got != "X-Original-URL" {
		t.Errorf("finding covers %q", got)
	}

	// From a trusted proxy, forwarding fields are believed or ignored as
	// configured; override fields are reported all the same.
	r = Analyze(Input{Head: []byte(head), TrustedPeer: true})
	if got := codes(r); got != "override_header/x-original-url override_header/x-http-method-override" {
		t.Errorf("trusted peer: %s", got)
	}
	for _, c := range []string{CodeOverrideHeader, CodeForwardingUntrusted} {
		if attackCodes[c] {
			t.Errorf("%s is an attack marker", c)
		}
	}
}

// TestForwardingFieldsShared: the web UI marks the same forwarding fields as
// not trusted.
func TestForwardingFieldsShared(t *testing.T) {
	b, err := os.ReadFile("../../web/src/lib/testdata/forwarding-fields.json")
	if err != nil {
		t.Fatal(err)
	}
	var shared struct {
		Fields []string `json:"fields"`
	}
	if err := json.Unmarshal(b, &shared); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(shared.Fields, ForwardingFields) {
		t.Errorf("shared %v, want %v", shared.Fields, ForwardingFields)
	}
}

func TestBasicAuthCode(t *testing.T) {
	r := analyze(req("/", "Authorization: Basic dXNlcjpwYXNz"), "")
	if !slices.Contains(r.Codes, CodeBasicAuth) || !slices.Contains(r.Codes, CodeBase64) {
		t.Errorf("codes %v", r.Codes)
	}
	if f := one(t, r, CodeBase64); f.Variant != "basic_auth" {
		t.Errorf("finding %+v", f)
	}
	// An ordinary Base64 token is no credential.
	r = analyze(req("/?t="+"dGhpcyBpcyBqdXN0IHNvbWUgdGV4dA=="), "")
	if slices.Contains(r.Codes, CodeBasicAuth) || !slices.Contains(r.Codes, CodeBase64) {
		t.Errorf("codes of a token %v", r.Codes)
	}
}
