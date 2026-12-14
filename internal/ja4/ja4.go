// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package ja4 computes the JA4 fingerprint of a TLS ClientHello, as FoxIO
// specifies it in "JA4: TLS Client Fingerprinting" (BSD 3-Clause). Only
// JA4 itself is implemented; the other methods of the JA4+ family are under
// a different license.
//
// A fingerprint has three parts, such as t13d1516h2_8daaf6152771_e5627efa2ab1:
// part a describes the ClientHello (protocol, version, server name, counts,
// application protocol), part b hashes the sorted cipher suites, part c the
// sorted extensions and the signature algorithms in their order. GREASE
// values (RFC 8701) are ignored everywhere.
package ja4

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

// Extension code points that JA4 treats apart.
const (
	extServerName = 0x0000
	extALPN       = 0x0010
)

// Lists are the lists of a ClientHello that parts b and c of JA4 are
// computed from, in the order the client sent them, GREASE values included.
type Lists struct {
	CipherSuites     []uint16
	Extensions       []uint16
	SignatureSchemes []uint16
}

// Hello is what JA4 reads from a ClientHello.
type Hello struct {
	Lists
	// Versions are the versions of the supported_versions extension or,
	// without it, the versions crypto/tls derives from the legacy version:
	// that version and every older one it knows. The highest is what JA4
	// takes in both cases, except for a legacy version above TLS 1.3, for
	// which crypto/tls lists TLS 1.3 and the specification says "00".
	Versions []uint16
	// ALPN is the first application protocol the client offered, nil
	// without the extension.
	ALPN []byte
}

// Forms are the forms of JA4 for one ClientHello. The raw forms show the
// lists that the hashed forms hash; the original forms keep the order of
// the client and include the server name and ALPN extensions.
type Forms struct {
	JA4   string // ja4: sorted, hashed
	Raw   string // ja4_r: sorted, not hashed
	Orig  string // ja4_o: original order, hashed
	RawOr string // ja4_ro: original order, not hashed
}

// Size is the length of a fingerprint.
const Size = 36

// Fingerprint returns the JA4 fingerprint of h.
func Fingerprint(h *Hello) string {
	return Compute(h).JA4
}

// Compute returns the forms of JA4 for h.
func Compute(h *Hello) Forms {
	return FormsOf(PartA(h), &h.Lists)
}

// FormsOf returns the forms of JA4 for the lists of a ClientHello and part
// a, which was computed when the ClientHello arrived: part a needs the
// versions of the ClientHello, which are not kept.
func FormsOf(a string, l *Lists) Forms {
	ciphers := withoutGREASE(l.CipherSuites)
	exts := withoutGREASE(l.Extensions)
	sigs := hexList(withoutGREASE(l.SignatureSchemes))

	sortedCiphers := hexList(sorted(ciphers))
	sortedExts := hexList(sorted(slices.DeleteFunc(slices.Clone(exts), func(e uint16) bool {
		return e == extServerName || e == extALPN
	})))
	origCiphers, origExts := hexList(ciphers), hexList(exts)

	return Forms{
		JA4:   a + "_" + hash(sortedCiphers) + "_" + hash(withSigs(sortedExts, sigs)),
		Raw:   a + "_" + sortedCiphers + "_" + withSigs(sortedExts, sigs),
		Orig:  a + "_" + hash(origCiphers) + "_" + hash(withSigs(origExts, sigs)),
		RawOr: a + "_" + origCiphers + "_" + withSigs(origExts, sigs),
	}
}

// withSigs appends the signature algorithms to a list of extensions. Without
// signature algorithms, the list ends without an underscore. Without
// extensions, there is nothing to append to: part c is then all zeros.
func withSigs(exts, sigs string) string {
	if exts == "" || sigs == "" {
		return exts
	}
	return exts + "_" + sigs
}

// PartA returns part a of the fingerprint of h, such as t13d1516h2.
func PartA(h *Hello) string {
	var b strings.Builder
	b.Grow(10)
	// Skopos reads TLS over TCP only: never QUIC or DTLS.
	b.WriteByte('t')
	b.WriteString(versionCode(highest(h.Versions)))
	if slices.Contains(h.Extensions, extServerName) {
		b.WriteByte('d')
	} else {
		b.WriteByte('i')
	}
	b.WriteString(count(h.CipherSuites))
	b.WriteString(count(h.Extensions))
	b.WriteString(alpnCode(h.ALPN))
	return b.String()
}

// highest returns the highest version that is not GREASE, 0 if there is
// none.
func highest(versions []uint16) uint16 {
	var v uint16
	for _, x := range versions {
		if !IsGREASE(x) && x > v {
			v = x
		}
	}
	return v
}

func versionCode(v uint16) string {
	switch v {
	case 0x0304:
		return "13"
	case 0x0303:
		return "12"
	case 0x0302:
		return "11"
	case 0x0301:
		return "10"
	case 0x0300:
		return "s3"
	case 0x0002:
		return "s2"
	case 0xfeff:
		return "d1"
	case 0xfefd:
		return "d2"
	case 0xfefc:
		return "d3"
	default:
		return "00"
	}
}

// count returns the number of values that are not GREASE in two digits, 99
// for more.
func count(list []uint16) string {
	n := 0
	for _, v := range list {
		if !IsGREASE(v) {
			n++
		}
	}
	if n > 99 {
		n = 99
	}
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// alpnCode returns the first and the last character of the first
// application protocol if both are ASCII letters or digits, and otherwise
// the first and the last character of its hexadecimal form. Without one, it
// is "00".
func alpnCode(p []byte) string {
	if len(p) == 0 {
		return "00"
	}
	first, last := p[0], p[len(p)-1]
	if alnum(first) && alnum(last) {
		return string([]byte{first, last})
	}
	return string([]byte{hexDigits[first>>4], hexDigits[last&0x0f]})
}

const hexDigits = "0123456789abcdef"

func alnum(c byte) bool {
	return '0' <= c && c <= '9' || 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z'
}

// IsGREASE reports whether v is one of the values that RFC 8701 reserves
// for clients to send at random: 0x0a0a, 0x1a1a, ... 0xfafa.
func IsGREASE(v uint16) bool {
	return v&0x0f0f == 0x0a0a && v>>8 == v&0xff
}

func withoutGREASE(list []uint16) []uint16 {
	out := make([]uint16, 0, len(list))
	for _, v := range list {
		if !IsGREASE(v) {
			out = append(out, v)
		}
	}
	return out
}

func sorted(list []uint16) []uint16 {
	s := slices.Clone(list)
	slices.Sort(s)
	return s
}

// hexList writes the values as four lower-case hexadecimal digits each,
// separated by commas.
func hexList(list []uint16) string {
	if len(list) == 0 {
		return ""
	}
	b := make([]byte, 0, 5*len(list))
	for i, v := range list {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, hexDigits[v>>12], hexDigits[v>>8&0xf], hexDigits[v>>4&0xf], hexDigits[v&0xf])
	}
	return string(b)
}

// hash returns the first 12 hexadecimal digits of the SHA-256 of s, and 12
// zeros for an empty list.
func hash(s string) string {
	if s == "" {
		return "000000000000"
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// Valid reports whether s has the form of a fingerprint: part a with a
// known protocol, version code and server name flag, two counts and two
// letters or digits, then two parts of 12 lower-case hexadecimal digits.
func Valid(s string) bool {
	if len(s) != Size || s[10] != '_' || s[23] != '_' {
		return false
	}
	if !strings.ContainsRune("tqd", rune(s[0])) || !slices.Contains(versionCodes, s[1:3]) || (s[3] != 'd' && s[3] != 'i') {
		return false
	}
	for i := 4; i < 8; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	if !alnum(s[8]) || !alnum(s[9]) {
		return false
	}
	for _, part := range []string{s[11:23], s[24:]} {
		for i := range len(part) {
			if c := part[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}

var versionCodes = []string{"13", "12", "11", "10", "s3", "s2", "d1", "d2", "d3", "00"}
