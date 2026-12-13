// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package tlsca

import (
	"container/list"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Bounds of the leaf certificates.
const (
	// leafValidity is how long a leaf is valid. A leaf is made again
	// when half of it has passed, so that no client gets one that is
	// about to expire.
	leafValidity = 7 * 24 * time.Hour
	// MaxLeaves bounds the leaves kept in memory. Every server name a
	// client sends can make one; beyond the bound, the least recently
	// used one is dropped and made again when it is asked for.
	MaxLeaves = 1024
	// fallbackName is the name of the leaf for a client that sent no
	// usable server name on a connection without a local address.
	fallbackName = "localhost"
)

// Issuer makes leaf certificates signed by the CA, one for each host, with
// an ECDSA key and, for clients that cannot use ECDSA, an RSA key. Both keys
// are made once per process and shared by all leaves: a key per leaf would
// let any client make Skopos generate keys, and the leaves are not meant to
// protect anything a client sends.
type Issuer struct {
	ca     *CA
	now    func() time.Time
	ecKey  crypto.Signer
	rsaKey crypto.Signer

	mu     sync.Mutex
	leaves map[leafKey]*list.Element
	order  *list.List // of *leafEntry, most recently used first
}

type leafKey struct {
	name string // a DNS name or the text of an IP address
	rsa  bool
}

// leafEntry is a leaf in the cache, or one that is being made: ready is
// closed when cert or err is set.
type leafEntry struct {
	key   leafKey
	ready chan struct{}
	cert  *tls.Certificate
	err   error
	// renew is when the leaf is made again.
	renew time.Time
}

// NewIssuer makes the keys of the leaves. now is for tests; nil means
// time.Now.
func NewIssuer(ca *CA, now func() time.Time) (*Issuer, error) {
	if now == nil {
		now = time.Now
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	return &Issuer{
		ca: ca, now: now, ecKey: ecKey, rsaKey: rsaKey,
		leaves: map[leafKey]*list.Element{}, order: list.New(),
	}, nil
}

// GetCertificate returns a leaf for the host a client asked for, as
// tls.Config.GetCertificate. The host is the server name (SNI) if it is a
// valid DNS name or IP address, else the local address of the connection,
// so that a client that sent no name, or one that cannot be a name, still
// completes the handshake and its request is recorded. The ECDSA leaf goes
// to every client that supports it, the RSA leaf to the others.
func (i *Issuer) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	name := LeafName(hello.ServerName, localAddr(hello.Conn))
	ec, err := i.leaf(leafKey{name: name})
	if err != nil {
		return nil, err
	}
	if hello.SupportsCertificate(ec) == nil {
		return ec, nil
	}
	return i.leaf(leafKey{name: name, rsa: true})
}

// localAddr returns the local IP address of c, the zero address if there
// is none.
func localAddr(c net.Conn) netip.Addr {
	if c == nil {
		return netip.Addr{}
	}
	if a, ok := c.LocalAddr().(*net.TCPAddr); ok {
		if ip, ok := netip.AddrFromSlice(a.IP); ok {
			return ip.Unmap()
		}
	}
	return netip.Addr{}
}

// LeafName returns the name a leaf is made for: the server name in ASCII
// lower case if it is a valid DNS name, the IP address it names, else the
// local address, else "localhost". It never returns a name that a client
// sent unchecked.
func LeafName(serverName string, local netip.Addr) string {
	if ip, err := netip.ParseAddr(serverName); err == nil && ip.Zone() == "" {
		return ip.Unmap().String()
	}
	if n, ok := dnsName(serverName); ok {
		return n
	}
	if local.IsValid() && !local.IsUnspecified() {
		return local.String()
	}
	return fallbackName
}

// dnsName checks a server name as a DNS name of letters, digits, hyphens
// and underscores, and returns it in ASCII lower case. Underscores are
// allowed, because hosts such as "_dmarc.example" exist and clients accept
// them; wildcards are not, because a client that sends one asks for no
// particular host.
func dnsName(s string) (string, bool) {
	if s == "" || len(s) > 253 {
		return "", false
	}
	b := []byte(s)
	start := 0
	for j := 0; j <= len(b); j++ {
		if j == len(b) || b[j] == '.' {
			label := b[start:j]
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return "", false
			}
			start = j + 1
			continue
		}
		c := b[j]
		switch {
		case 'A' <= c && c <= 'Z':
			b[j] = c + 'a' - 'A'
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '_':
		default:
			return "", false
		}
	}
	return string(b), true
}

// leaf returns the cached leaf for k or makes one. Making a leaf costs one
// signature of the CA. It happens outside the lock, so that clients of
// cached hosts never wait for a client that asks for a new one; clients
// asking for the same new host wait for the one leaf being made.
func (i *Issuer) leaf(k leafKey) (*tls.Certificate, error) {
	now := i.now()
	i.mu.Lock()
	if el, ok := i.leaves[k]; ok {
		e := el.Value.(*leafEntry) //nolint:forcetypeassert // the list holds nothing else
		select {
		case <-e.ready:
			if now.Before(e.renew) {
				i.order.MoveToFront(el)
				i.mu.Unlock()
				return e.cert, nil
			}
			i.remove(el)
		default:
			// Being made by another client.
			i.mu.Unlock()
			<-e.ready
			return e.cert, e.err
		}
	}
	e := &leafEntry{key: k, ready: make(chan struct{})}
	el := i.order.PushFront(e)
	i.leaves[k] = el
	for i.order.Len() > MaxLeaves {
		i.remove(i.order.Back())
	}
	i.mu.Unlock()

	cert, err := i.make(k, now)

	i.mu.Lock()
	e.cert, e.err = cert, err
	if err == nil {
		e.renew = now.Add(leafValidity / 2)
		if cert.Leaf.NotAfter.Before(e.renew) {
			e.renew = cert.Leaf.NotAfter
		}
	} else if i.leaves[k] == el {
		// A failure is not cached: the next client tries again.
		i.remove(el)
	}
	close(e.ready)
	i.mu.Unlock()
	return cert, err
}

// remove drops a leaf from the cache. A client waiting for it still gets
// it.
func (i *Issuer) remove(el *list.Element) {
	i.order.Remove(el)
	delete(i.leaves, el.Value.(*leafEntry).key) //nolint:forcetypeassert // the list holds nothing else
}

// make signs a leaf for k. It is valid for leafValidity, but not beyond the
// CA.
func (i *Issuer) make(k leafKey, now time.Time) (*tls.Certificate, error) {
	ca := i.ca.cert
	notAfter := now.Add(leafValidity)
	if notAfter.After(ca.NotAfter) {
		notAfter = ca.NotAfter
	}
	if !now.Before(notAfter) {
		return nil, errors.New("tls: the CA has expired")
	}
	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		// Old clients read the host from the common name.
		Subject:     pkix.Name{CommonName: k.name},
		NotBefore:   now.Add(-time.Hour),
		NotAfter:    notAfter,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		// A leaf is no CA.
		BasicConstraintsValid: true,
	}
	if ip, err := netip.ParseAddr(k.name); err == nil {
		tmpl.IPAddresses = []net.IP{ip.AsSlice()}
	} else {
		tmpl.DNSNames = []string{k.name}
	}
	key := i.ecKey
	if k.rsa {
		key = i.rsaKey
		// RSA key exchange encrypts the premaster secret to the key of
		// the leaf.
		tmpl.KeyUsage |= x509.KeyUsageKeyEncipherment
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, key.Public(), i.ca.key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der, ca.Raw}, PrivateKey: key, Leaf: leaf}, nil
}

// Leaves returns the number of leaves kept, for tests.
func (i *Issuer) Leaves() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.order.Len()
}

// CipherSuites returns every cipher suite of TLS 1.0 to 1.2 that crypto/tls
// implements, the insecure ones included. The capture listener records what
// clients send, and an old client that offers nothing better would
// otherwise fail the handshake before its request is seen. crypto/tls
// chooses by its own preference, so a client that offers a secure suite
// gets one.
func CipherSuites() []uint16 {
	var ids []uint16
	for _, s := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
		for _, v := range s.SupportedVersions {
			if v < tls.VersionTLS13 {
				ids = append(ids, s.ID)
				break
			}
		}
	}
	return ids
}
