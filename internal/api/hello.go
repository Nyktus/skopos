// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"crypto/tls"
	"strings"

	"github.com/Koebes26/skopos/internal/ja4"
	"github.com/Koebes26/skopos/internal/store"
)

// clientHelloJSON is what a request kept of its ClientHello beyond the
// fingerprint: the other forms of JA4, and the lists the fingerprint was
// computed from, in the order of the client, GREASE values included.
type clientHelloJSON struct {
	JA4R             string     `json:"ja4_r"`
	JA4O             string     `json:"ja4_o"`
	JA4RO            string     `json:"ja4_ro"`
	CipherSuites     []codeJSON `json:"cipher_suites"`
	Extensions       []codeJSON `json:"extensions"`
	SignatureSchemes []codeJSON `json:"signature_schemes"`
}

// codeJSON is a code point of a TLS registry with its name, null for one
// Skopos does not know. GREASE marks the values that RFC 8701 reserves for
// clients to send at random, which JA4 ignores.
type codeJSON struct {
	Code   uint16  `json:"code"`
	Name   *string `json:"name"`
	GREASE bool    `json:"grease"`
}

// clientHelloOf returns the ClientHello of a request, nil when its
// fingerprint was not computed. Part a of the fingerprint comes from the
// stored fingerprint: it needs the versions of the ClientHello, which are
// not kept.
func clientHelloOf(req *store.Request) *clientHelloJSON {
	if req.TLS == nil || req.Hello == nil || !ja4.Valid(req.TLS.JA4) {
		return nil
	}
	h := req.Hello
	f := ja4.FormsOf(req.TLS.JA4[:10], &ja4.Lists{
		CipherSuites: h.CipherSuites, Extensions: h.Extensions, SignatureSchemes: h.SignatureSchemes,
	})
	return &clientHelloJSON{
		JA4R: f.Raw, JA4O: f.Orig, JA4RO: f.RawOr,
		CipherSuites:     codes(h.CipherSuites, cipherSuiteName),
		Extensions:       codes(h.Extensions, func(c uint16) string { return extensionNames[c] }),
		SignatureSchemes: codes(h.SignatureSchemes, func(c uint16) string { return signatureSchemeNames[c] }),
	}
}

func codes(list []uint16, name func(uint16) string) []codeJSON {
	out := make([]codeJSON, len(list))
	for i, c := range list {
		out[i] = codeJSON{Code: c, GREASE: ja4.IsGREASE(c)}
		if n := name(c); n != "" && !out[i].GREASE {
			out[i].Name = &n
		}
	}
	return out
}

// cipherSuiteName returns the name crypto/tls gives a cipher suite, "" for
// one it does not know, for which it gives the code point in hexadecimal.
func cipherSuiteName(c uint16) string {
	n := tls.CipherSuiteName(c)
	if strings.HasPrefix(n, "0x") {
		return ""
	}
	return n
}

// extensionNames are the names of TLS extensions in the IANA registry "TLS
// ExtensionType Values" that clients commonly send.
var extensionNames = map[uint16]string{
	0x0000: "server_name",
	0x0001: "max_fragment_length",
	0x0005: "status_request",
	0x000a: "supported_groups",
	0x000b: "ec_point_formats",
	0x000d: "signature_algorithms",
	0x000f: "heartbeat",
	0x0010: "application_layer_protocol_negotiation",
	0x0012: "signed_certificate_timestamp",
	0x0015: "padding",
	0x0016: "encrypt_then_mac",
	0x0017: "extended_master_secret",
	0x001b: "compress_certificate",
	0x001c: "record_size_limit",
	0x0022: "delegated_credential",
	0x0023: "session_ticket",
	0x0029: "pre_shared_key",
	0x002a: "early_data",
	0x002b: "supported_versions",
	0x002c: "cookie",
	0x002d: "psk_key_exchange_modes",
	0x0031: "post_handshake_auth",
	0x0032: "signature_algorithms_cert",
	0x0033: "key_share",
	0x0039: "quic_transport_parameters",
	0xfe0d: "encrypted_client_hello",
	0xff01: "renegotiation_info",
}

// signatureSchemeNames are the names of signature algorithms in the IANA
// registry "TLS SignatureScheme".
var signatureSchemeNames = map[uint16]string{
	0x0201: "rsa_pkcs1_sha1",
	0x0203: "ecdsa_sha1",
	0x0401: "rsa_pkcs1_sha256",
	0x0403: "ecdsa_secp256r1_sha256",
	0x0501: "rsa_pkcs1_sha384",
	0x0503: "ecdsa_secp384r1_sha384",
	0x0601: "rsa_pkcs1_sha512",
	0x0603: "ecdsa_secp521r1_sha512",
	0x0804: "rsa_pss_rsae_sha256",
	0x0805: "rsa_pss_rsae_sha384",
	0x0806: "rsa_pss_rsae_sha512",
	0x0807: "ed25519",
	0x0808: "ed448",
	0x0809: "rsa_pss_pss_sha256",
	0x080a: "rsa_pss_pss_sha384",
	0x080b: "rsa_pss_pss_sha512",
}
