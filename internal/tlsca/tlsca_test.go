// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package tlsca

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func load(t *testing.T, dir string, now time.Time) *CA {
	t.Helper()
	ca, err := Load(context.Background(), dir, "", now, quiet())
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func TestLoadCreatesAndKeeps(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ca := load(t, dir, t0)
	for _, name := range []string{CertFile, KeyFile} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, want 0600", name, fi.Mode().Perm())
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("data directory holds %d files, want the two of the CA", len(entries))
	}
	c := ca.Certificate()
	if !c.IsCA || !c.MaxPathLenZero || c.KeyUsage&x509.KeyUsageCertSign == 0 {
		t.Errorf("CA certificate: IsCA %v, MaxPathLenZero %v, usage %v", c.IsCA, c.MaxPathLenZero, c.KeyUsage)
	}
	if _, ok := ca.key.(*ecdsa.PrivateKey); !ok {
		t.Errorf("CA key is %T, want ECDSA", ca.key)
	}

	again := load(t, dir, t0.Add(24*time.Hour))
	if again.Fingerprint() != ca.Fingerprint() {
		t.Error("second start made a new CA")
	}
	if f := ca.Fingerprint(); len(f) != 32*3-1 || strings.Trim(f, "0123456789ABCDEF:") != "" {
		t.Errorf("fingerprint %q", f)
	}
}

// The name of the CA reaches every client of the HTTPS listener. It must not
// name Skopos, so that nobody can search for instances by it.
func TestLoadNamesTheCA(t *testing.T) {
	t.Parallel()
	c := load(t, t.TempDir(), t0).Certificate()
	if !regexp.MustCompile(`^Root CA [0-9a-f]{8}$`).MatchString(c.Subject.CommonName) {
		t.Errorf("default common name %q", c.Subject.CommonName)
	}
	if s := c.Subject.String(); strings.Contains(strings.ToLower(s), "skopos") || len(c.Subject.Organization) != 0 {
		t.Errorf("subject %q names more than the common name", s)
	}

	dir := t.TempDir()
	named, err := Load(context.Background(), dir, "Lab Root CA", t0, quiet())
	if err != nil {
		t.Fatal(err)
	}
	if cn := named.Certificate().Subject.CommonName; cn != "Lab Root CA" {
		t.Errorf("configured common name %q", cn)
	}

	// A CA that exists keeps its name, and the log says so.
	var logs bytes.Buffer
	again, err := Load(context.Background(), dir, "Other CA", t0, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if again.Fingerprint() != named.Fingerprint() || !strings.Contains(logs.String(), "keeps the name") {
		t.Errorf("renamed CA: same %v, log:\n%s", again.Fingerprint() == named.Fingerprint(), logs.String())
	}
}

func TestLoadRefuses(t *testing.T) {
	t.Parallel()
	other := t.TempDir()
	load(t, other, t0)
	otherKey, err := os.ReadFile(filepath.Join(other, KeyFile)) //nolint:gosec // G304: a temporary directory of the test
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string]struct {
		setup func(dir string)
		now   time.Time
		want  string
	}{
		"only the certificate": {func(dir string) { mustRemove(t, dir, KeyFile) }, t0, KeyFile},
		"only the key":         {func(dir string) { mustRemove(t, dir, CertFile) }, t0, CertFile},
		"key of another CA":    {func(dir string) { mustWrite(t, dir, KeyFile, otherKey) }, t0, "does not belong"},
		"garbage certificate":  {func(dir string) { mustWrite(t, dir, CertFile, []byte("\x00\xff")) }, t0, "no PEM certificate"},
		"garbage key":          {func(dir string) { mustWrite(t, dir, KeyFile, []byte("-----BEGIN PRIVATE KEY-----\n")) }, t0, "no PEM private key"},
		"huge file":            {func(dir string) { mustWrite(t, dir, CertFile, bytes.Repeat([]byte("A"), maxFileBytes+1)) }, t0, "larger than"},
		"expired":              {func(string) {}, t0.Add(caValidity + time.Hour), "valid from"},
		"not yet valid":        {func(string) {}, t0.Add(-2 * time.Hour), "valid from"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			load(t, dir, t0)
			tc.setup(dir)
			_, err := Load(context.Background(), dir, "", tc.now, quiet())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "remove") {
				t.Errorf("Load = %v, want an error about %q that says how to start over", err, tc.want)
			}
		})
	}
}

func TestLoadWarnsAboutOpenFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	load(t, dir, t0)
	if err := os.Chmod(filepath.Join(dir, KeyFile), 0o644); err != nil { //nolint:gosec // G302: the mode under test
		t.Fatal(err)
	}
	var logs bytes.Buffer
	if _, err := Load(context.Background(), dir, "", t0, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "accessible to other users") || !strings.Contains(logs.String(), KeyFile) {
		t.Errorf("no warning about the key file:\n%s", logs.String())
	}
}

func TestWriteFileNeverReplaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mustWrite(t, dir, KeyFile, []byte("old"))
	if err := writeFile(dir, KeyFile, []byte("new")); err == nil {
		t.Error("writeFile replaced an existing file")
	}
	b, err := os.ReadFile(filepath.Join(dir, KeyFile)) //nolint:gosec // G304: a temporary directory of the test
	if err != nil || string(b) != "old" {
		t.Errorf("file = %q, %v", b, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("temporary file left behind: %v %v", entries, err)
	}
}

func mustRemove(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, dir, name string, b []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil { //nolint:gosec // G703: a temporary directory of the test
		t.Fatal(err)
	}
}

func TestLeafName(t *testing.T) {
	t.Parallel()
	local := netip.MustParseAddr("192.0.2.7")
	tests := []struct {
		sni   string
		local netip.Addr
		want  string
	}{
		{"Example.COM", local, "example.com"},
		{"_dmarc.example", local, "_dmarc.example"},
		{"a-b.example", local, "a-b.example"},
		{"198.51.100.1", local, "198.51.100.1"},
		{"2001:DB8::1", local, "2001:db8::1"},
		{"::ffff:198.51.100.1", local, "198.51.100.1"},
		{"", local, "192.0.2.7"},
		{"", netip.MustParseAddr("::ffff:192.0.2.8").Unmap(), "192.0.2.8"},
		{"", netip.Addr{}, "localhost"},
		{"", netip.IPv4Unspecified(), "localhost"},
		// Hostile names never reach a certificate.
		{"*.example.com", local, "192.0.2.7"},
		{"ex ample", local, "192.0.2.7"},
		{"exa\x00mple", local, "192.0.2.7"},
		{"bücher.example", local, "192.0.2.7"},
		{"-x.example", local, "192.0.2.7"},
		{"x-.example", local, "192.0.2.7"},
		{"a..b", local, "192.0.2.7"},
		{".example", local, "192.0.2.7"},
		{"example.com.", local, "192.0.2.7"},
		{strings.Repeat("a", 64) + ".example", local, "192.0.2.7"},
		{strings.Repeat("a.", 127) + "a", local, "192.0.2.7"},
		{"fe80::1%eth0", local, "192.0.2.7"},
		{"\x1b[31mred", local, "192.0.2.7"},
	}
	for _, tc := range tests {
		if got := LeafName(tc.sni, tc.local); got != tc.want {
			t.Errorf("LeafName(%q, %v) = %q, want %q", tc.sni, tc.local, got, tc.want)
		}
	}
}

func FuzzLeafName(f *testing.F) {
	for _, s := range []string{"example.com", "*.x", "1.2.3.4", "::1", "", "a\x00", "ÄÖ.example", "_x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sni string) {
		name := LeafName(sni, netip.MustParseAddr("192.0.2.7"))
		if name == "192.0.2.7" || name == fallbackName {
			return
		}
		if ip, err := netip.ParseAddr(name); err == nil {
			if ip.Zone() != "" || ip.Is4In6() {
				t.Fatalf("LeafName(%q) = %q", sni, name)
			}
			return
		}
		if n, ok := dnsName(name); !ok || n != name || !strings.EqualFold(name, sni) {
			t.Fatalf("LeafName(%q) = %q, not a checked DNS name", sni, name)
		}
	})
}

// handshake runs a TLS handshake between client and an issuer and returns
// the leaf the client got.
func handshake(t *testing.T, iss *Issuer, client *tls.Config, server *tls.Config) (*x509.Certificate, error) {
	t.Helper()
	if server == nil {
		//nolint:gosec // G402: the capture listener accepts old clients on purpose
		server = &tls.Config{GetCertificate: iss.GetCertificate, MinVersion: tls.VersionTLS10, CipherSuites: CipherSuites()}
	}
	c, s := net.Pipe()
	defer func() { _ = c.Close() }()
	defer func() { _ = s.Close() }()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan error, 1)
	go func() { done <- tls.Server(s, server).HandshakeContext(t.Context()) }()
	tc := tls.Client(c, client)
	err := tc.HandshakeContext(t.Context())
	if err != nil {
		_ = s.Close()
		<-done
		return nil, err
	}
	if err := <-done; err != nil {
		return nil, err
	}
	return tc.ConnectionState().PeerCertificates[0], nil
}

func TestIssuerHandshake(t *testing.T) {
	t.Parallel()
	ca := load(t, t.TempDir(), time.Now())
	iss, err := NewIssuer(ca, nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Certificate())

	// A modern client that trusts the CA verifies the leaf for its name.
	leaf, err := handshake(t, iss, &tls.Config{RootCAs: roots, ServerName: "Api.Example", MinVersion: tls.VersionTLS12}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := leaf.PublicKey.(*ecdsa.PublicKey); !ok || leaf.Subject.CommonName != "api.example" {
		t.Errorf("leaf for a modern client: %T, CN %q", leaf.PublicKey, leaf.Subject.CommonName)
	}

	// A client of TLS 1.0 that offers only RSA key exchange gets the RSA
	// leaf, and the handshake succeeds.
	old := &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // G402: the client of the test checks the leaf itself
		ServerName:         "old.example", MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10,
		CipherSuites: []uint16{tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA},
	}
	leaf, err = handshake(t, iss, old, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := leaf.PublicKey.(*rsa.PublicKey); !ok {
		t.Errorf("leaf for an RSA-only client has a %T key", leaf.PublicKey)
	}
	if leaf.KeyUsage&x509.KeyUsageKeyEncipherment == 0 {
		t.Error("RSA leaf cannot encipher keys")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "old.example"}); err != nil {
		t.Errorf("RSA leaf does not verify: %v", err)
	}

	// Without a server name and without a local address (net.Pipe has
	// none), the leaf names the fallback.
	leaf, err = handshake(t, iss, &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // G402: checked below
		MinVersion:         tls.VersionTLS12,
	}, nil)
	if err != nil || leaf.Subject.CommonName != fallbackName {
		t.Errorf("leaf without a server name and local address: %v, %v", leaf, err)
	}
}

func TestIssuerLocalAddress(t *testing.T) {
	t.Parallel()
	ca := load(t, t.TempDir(), time.Now())
	iss, err := NewIssuer(ca, nil)
	if err != nil {
		t.Fatal(err)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_ = tls.Server(c, &tls.Config{GetCertificate: iss.GetCertificate, MinVersion: tls.VersionTLS12}).HandshakeContext(t.Context())
	}()
	roots := x509.NewCertPool()
	roots.AddCert(ca.Certificate())
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	// An IP address in the URL: clients send no server name.
	nc, err := d.DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nc.Close() }()
	c := nc.(*tls.Conn) //nolint:forcetypeassert // tls.Dialer returns *tls.Conn
	leaf := c.ConnectionState().PeerCertificates[0]
	if len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(net.IPv4(127, 0, 0, 1)) || len(leaf.DNSNames) != 0 {
		t.Errorf("leaf without a server name: IPs %v, names %v", leaf.IPAddresses, leaf.DNSNames)
	}
}

func TestIssuerCache(t *testing.T) {
	t.Parallel()
	now := t0
	ca := load(t, t.TempDir(), t0)
	iss, err := NewIssuer(ca, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	a1, err := iss.leaf(leafKey{name: "a.example"})
	if err != nil {
		t.Fatal(err)
	}
	a2, _ := iss.leaf(leafKey{name: "a.example"})
	if a1 != a2 {
		t.Error("a second client for the same host got a new leaf")
	}
	if !a1.Leaf.NotAfter.Equal(t0.Add(leafValidity)) {
		t.Errorf("leaf valid until %v", a1.Leaf.NotAfter)
	}

	// Past half of its validity, a leaf is made again.
	now = t0.Add(leafValidity/2 + time.Second)
	a3, _ := iss.leaf(leafKey{name: "a.example"})
	if a3 == a1 || !a3.Leaf.NotAfter.After(a1.Leaf.NotAfter) {
		t.Error("an old leaf was not made again")
	}

	// A client sending a new name every time cannot grow the cache.
	for n := range MaxLeaves + 50 {
		if _, err := iss.leaf(leafKey{name: fmt.Sprintf("h%d.example", n)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := iss.Leaves(); n != MaxLeaves {
		t.Errorf("cache holds %d leaves, want %d", n, MaxLeaves)
	}
	// The least recently used went first.
	iss.mu.Lock()
	_, oldest := iss.leaves[leafKey{name: "a.example"}]
	_, newest := iss.leaves[leafKey{name: fmt.Sprintf("h%d.example", MaxLeaves+49)}]
	iss.mu.Unlock()
	if oldest || !newest {
		t.Errorf("after eviction: oldest kept %v, newest kept %v", oldest, newest)
	}
}

func TestIssuerStopsAtTheCA(t *testing.T) {
	t.Parallel()
	ca := load(t, t.TempDir(), t0)
	end := ca.Certificate().NotAfter
	now := end.Add(-time.Hour)
	iss, err := NewIssuer(ca, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := iss.leaf(leafKey{name: "a.example"})
	if err != nil {
		t.Fatal(err)
	}
	if !leaf.Leaf.NotAfter.Equal(end) {
		t.Errorf("leaf outlives its CA: %v after %v", leaf.Leaf.NotAfter, end)
	}
	now = end
	if _, err := iss.leaf(leafKey{name: "b.example"}); err == nil {
		t.Error("a leaf was made after the CA expired")
	}
}

// gatedSigner signs only once gate is closed, and says when it was asked.
type gatedSigner struct {
	crypto.Signer
	asked chan struct{}
	gate  chan struct{}
}

func (g *gatedSigner) Sign(r io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	select {
	case g.asked <- struct{}{}:
	default:
	}
	<-g.gate
	return g.Signer.Sign(r, digest, opts)
}

func TestIssuerSignsOutsideTheLock(t *testing.T) {
	t.Parallel()
	ca := load(t, t.TempDir(), time.Now())
	iss, err := NewIssuer(ca, nil)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := iss.leaf(leafKey{name: "cached.example"})
	if err != nil {
		t.Fatal(err)
	}
	g := &gatedSigner{Signer: ca.key, asked: make(chan struct{}, 1), gate: make(chan struct{})}
	ca.key = g

	// A client asks for a new host, and its leaf waits for the CA.
	type result struct {
		cert *tls.Certificate
		err  error
	}
	slow := make(chan result, 2)
	go func() {
		c, err := iss.leaf(leafKey{name: "new.example"})
		slow <- result{c, err}
	}()
	<-g.asked
	// A second client for the same host waits for the same leaf.
	go func() {
		c, err := iss.leaf(leafKey{name: "new.example"})
		slow <- result{c, err}
	}()

	// A client of a cached host is not held up meanwhile.
	got := make(chan *tls.Certificate, 1)
	go func() {
		c, _ := iss.leaf(leafKey{name: "cached.example"})
		got <- c
	}()
	select {
	case c := <-got:
		if c != cached {
			t.Error("the cached host got another leaf")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a cached host waited for a leaf of another host")
	}

	close(g.gate)
	a, b := <-slow, <-slow
	if a.err != nil || b.err != nil || a.cert != b.cert {
		t.Errorf("two clients of one new host: %v %v, same leaf %v", a.err, b.err, a.cert == b.cert)
	}
	if n := iss.Leaves(); n != 2 {
		t.Errorf("cache holds %d leaves, want 2", n)
	}
}

// failingSigner never signs.
type failingSigner struct{ crypto.Signer }

func (failingSigner) Sign(io.Reader, []byte, crypto.SignerOpts) ([]byte, error) {
	return nil, errors.New("no signature")
}

func TestIssuerDoesNotCacheFailures(t *testing.T) {
	t.Parallel()
	ca := load(t, t.TempDir(), time.Now())
	iss, err := NewIssuer(ca, nil)
	if err != nil {
		t.Fatal(err)
	}
	good := ca.key
	ca.key = failingSigner{good}
	if _, err := iss.leaf(leafKey{name: "a.example"}); err == nil {
		t.Fatal("a leaf without a signature")
	}
	if n := iss.Leaves(); n != 0 {
		t.Errorf("a failure was cached: %d leaves", n)
	}
	ca.key = good
	if _, err := iss.leaf(leafKey{name: "a.example"}); err != nil {
		t.Errorf("the next client did not try again: %v", err)
	}
}
