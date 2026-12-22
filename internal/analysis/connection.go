// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"crypto/tls"

	"github.com/Koebes26/skopos/internal/rawhttp"
)

// Findings about the connection and the fields that name another client,
// path or method than the request itself. They need what Skopos recorded
// about the connection besides the bytes: the TLS parameters it negotiated
// and whether the peer was a trusted proxy.

// Codes of the connection and of fields that claim to speak for a proxy.
const (
	// CodeTLSOldVersion is a connection of TLS 1.0 or 1.1. Skopos accepts
	// them only when the operator lowered the least version.
	CodeTLSOldVersion = "tls_old_version"
	// CodeTLSWeakCipher is a negotiated cipher suite with RC4, 3DES, the
	// key exchange by RSA or CBC.
	CodeTLSWeakCipher = "tls_weak_cipher"
	// CodeOverrideHeader is a field that asks a server behind a proxy to
	// use another path or method than the request line.
	CodeOverrideHeader = "override_header"
	// CodeForwardingUntrusted is a forwarding field from a peer that is not
	// a trusted proxy: anybody can send it, and Skopos does not believe it.
	CodeForwardingUntrusted = "forwarding_untrusted"
)

// TLS holds the parameters of the TLS connection a request came on.
type TLS struct {
	Version     uint16
	CipherSuite uint16
}

// oldVersions are the versions of TLS that are reported, with their
// variant. Go negotiates nothing older.
var oldVersions = map[uint16]string{
	tls.VersionTLS10: "tls1_0",
	tls.VersionTLS11: "tls1_1",
}

// cipherWeakness says for every cipher suite crypto/tls knows what makes it
// weak, the worst reason first: RC4 and 3DES are broken ciphers, the key
// exchange by RSA has no forward secrecy, and CBC with HMAC invites padding
// oracles. An empty value is a suite without a weakness. A test makes sure
// every suite of crypto/tls is here, so that a new one is placed by hand.
var cipherWeakness = map[uint16]string{
	tls.TLS_RSA_WITH_RC4_128_SHA:                      "rc4",
	tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA:                 "3des",
	tls.TLS_RSA_WITH_AES_128_CBC_SHA:                  "rsa_kex",
	tls.TLS_RSA_WITH_AES_256_CBC_SHA:                  "rsa_kex",
	tls.TLS_RSA_WITH_AES_128_CBC_SHA256:               "rsa_kex",
	tls.TLS_RSA_WITH_AES_128_GCM_SHA256:               "rsa_kex",
	tls.TLS_RSA_WITH_AES_256_GCM_SHA384:               "rsa_kex",
	tls.TLS_ECDHE_ECDSA_WITH_RC4_128_SHA:              "rc4",
	tls.TLS_ECDHE_RSA_WITH_RC4_128_SHA:                "rc4",
	tls.TLS_ECDHE_RSA_WITH_3DES_EDE_CBC_SHA:           "3des",
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA:          "cbc",
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA:          "cbc",
	tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA:            "cbc",
	tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA:            "cbc",
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256:       "cbc",
	tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256:         "cbc",
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256:       "",
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384:       "",
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256:         "",
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384:         "",
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256:   "",
	tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256: "",
	tls.TLS_AES_128_GCM_SHA256:                        "",
	tls.TLS_AES_256_GCM_SHA384:                        "",
	tls.TLS_CHACHA20_POLY1305_SHA256:                  "",
}

// analyzeTLS reports an old version and a weak cipher suite of the
// connection. Neither has a place in the bytes.
func analyzeTLS(c *collector, list *[]*node, t *TLS) {
	if t == nil {
		return
	}
	if v, ok := oldVersions[t.Version]; ok {
		c.add(list, Finding{Code: CodeTLSOldVersion, Variant: v, In: InNone}, nil)
	}
	if v := cipherWeakness[t.CipherSuite]; v != "" {
		c.add(list, Finding{Code: CodeTLSWeakCipher, Variant: v, In: InNone}, nil)
	}
}

// overrideFields ask a server behind a proxy to take another path or method
// than the request line, which gets past rules of the proxy for paths.
var overrideFields = []string{"x-original-url", "x-rewrite-url", "x-http-method-override", "x-http-method", "x-method-override"}

// ForwardingFields name a client, scheme or host on behalf of a proxy. They
// are believed only from a trusted proxy, and only the one field the
// operator configured; the web UI marks them in the same list.
var ForwardingFields = []string{
	"forwarded", "x-forwarded-for", "x-forwarded-proto", "x-forwarded-host", "x-forwarded-port", "x-forwarded-prefix",
	"x-forwarded-server", "x-real-ip", "x-client-ip", "true-client-ip", "cf-connecting-ip",
}

// analyzeFields reports override fields, and forwarding fields from a peer
// that is not a trusted proxy. A finding covers the name of the field; its
// variant is the name from the list, never the bytes.
func analyzeFields(c *collector, list *[]*node, h *rawhttp.Head, trustedPeer bool) {
	for i := range h.Fields {
		f := &h.Fields[i]
		if f.NoColon {
			continue
		}
		if name, ok := listed(f.Name, overrideFields); ok {
			c.add(list, Finding{Code: CodeOverrideHeader, Variant: name, In: InHead, Start: f.Start, End: f.Start + len(f.Name)}, nil)
		}
		if trustedPeer {
			continue
		}
		if name, ok := listed(f.Name, ForwardingFields); ok {
			c.add(list, Finding{Code: CodeForwardingUntrusted, Variant: name, In: InHead, Start: f.Start, End: f.Start + len(f.Name)}, nil)
		}
	}
}

// listed returns the entry of names that name equals without regard to
// ASCII case.
func listed(name []byte, names []string) (string, bool) {
	for _, n := range names {
		if equalFold(name, n) {
			return n, true
		}
	}
	return "", false
}
