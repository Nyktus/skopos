// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"math"
	"regexp"
	"slices"
	"unicode"
	"unicode/utf8"
)

// Tokens: runs of the characters of Base64 and Base64url, which hold most
// encoded values, hashes and secrets. A token is reported by the most
// precise detector that recognizes it: JWT and crypt hashes first, then hex
// and hash lengths, Base64 that decodes to something readable, and high
// entropy for the rest.

const (
	// minBase64 is the shortest token that is decoded, without padding: it
	// holds 12 bytes or more.
	minBase64 = 16
	// minHex is the shortest hex block: 16 bytes or more.
	minHex = 32
	// minEntropyToken and tokenEntropy follow truffleHog and detect-secrets
	// (4.5 bits per character for Base64), with a longer minimum, because
	// HTTP is full of short IDs.
	minEntropyToken = 32
	tokenEntropy    = 4.5
	// minEntropyBody and bodyEntropy mark a body that looks compressed or
	// encrypted.
	minEntropyBody = 256
	bodyEntropy    = 7.5
	// printableShare of the runes of decoded text must be printable for it
	// to count as readable.
	printableShare = 0.9
)

var (
	reJWT     = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.ey[A-Za-z0-9_-]{2,}\.[A-Za-z0-9_-]*`)
	reCrypt   = regexp.MustCompile(`\$(?:1|2[abxy]|5|6)\$[./A-Za-z0-9$=]{8,}|\$argon2(?:id|i|d)\$[A-Za-z0-9$=,+/.]{10,}`)
	reToken   = regexp.MustCompile(`[A-Za-z0-9+/_-]+={0,2}`)
	reAlgNone = regexp.MustCompile(`(?i)"alg"\s*:\s*"none"`)
)

// claims are ranges that a precise detector has taken, sorted by start and
// without overlaps, so that no token inside them is reported again.
type claims [][2]int

// add inserts a range that overlaps no claim.
func (cl *claims) add(s, e int) {
	i, _ := slices.BinarySearchFunc(*cl, s, func(c [2]int, t int) int { return c[0] - t })
	*cl = slices.Insert(*cl, i, [2]int{s, e})
}

// overlaps reports whether [s, e) overlaps a claim. Claims do not overlap
// each other, so the ends are sorted too.
func (cl claims) overlaps(s, e int) bool {
	i, _ := slices.BinarySearchFunc(cl, e, func(c [2]int, t int) int { return c[0] - t })
	return i > 0 && cl[i-1][1] > s
}

// scanTokens finds JWTs, crypt hashes and tokens in b.
func scanTokens(c *collector, list *[]*node, b []byte, in Part, cl claims) {
	eachMatch(reJWT, b, func(s, e int) {
		if cl.overlaps(s, e) {
			return
		}
		parts := bytes.SplitN(b[s:e], []byte("."), 3)
		header, err1 := base64.RawURLEncoding.DecodeString(string(parts[0]))
		payload, err2 := base64.RawURLEncoding.DecodeString(string(parts[1]))
		if err1 != nil || err2 != nil || !bytes.HasPrefix(bytes.TrimLeft(header, " \t\r\n"), []byte("{")) {
			return
		}
		variant := ""
		if reAlgNone.Match(header) {
			variant = "alg_none"
		}
		c.add(list, Finding{Code: CodeJWT, Variant: variant, In: in, Start: s, End: e}, nil)
		h := s + len(parts[0])
		c.add(list, Finding{Code: CodeJWTHeader, In: in, Start: s, End: h}, header)
		c.add(list, Finding{Code: CodeJWTPayload, In: in, Start: h + 1, End: h + 1 + len(parts[1])}, payload)
		cl.add(s, e)
	})
	eachMatch(reCrypt, b, func(s, e int) {
		if cl.overlaps(s, e) {
			return
		}
		c.add(list, Finding{Code: CodeHash, Variant: cryptVariant(b[s:e]), In: in, Start: s, End: e}, nil)
		cl.add(s, e)
	})
	eachMatch(reToken, b, func(s, e int) {
		if !cl.overlaps(s, e) {
			token(c, list, b[s:e], s, in)
		}
	})
}

func cryptVariant(m []byte) string {
	switch {
	case bytes.HasPrefix(m, []byte("$1$")):
		return "md5_crypt"
	case bytes.HasPrefix(m, []byte("$2")):
		return "bcrypt"
	case bytes.HasPrefix(m, []byte("$5$")):
		return "sha256_crypt"
	case bytes.HasPrefix(m, []byte("$6$")):
		return "sha512_crypt"
	default:
		return "argon2"
	}
}

// token reports one token by the most precise detector that recognizes it.
func token(c *collector, list *[]*node, tok []byte, at int, in Part) {
	core := bytes.TrimRight(tok, "=")
	if len(core) >= minHex && hexToken(core) {
		end := at + len(core)
		if v, ok := hashLengths[len(core)]; ok {
			c.add(list, Finding{Code: CodeHash, Variant: v, In: in, Start: at, End: end}, nil)
		} else if len(core)%2 == 0 {
			decoded := make([]byte, len(core)/2)
			if _, err := hex.Decode(decoded, core); err == nil {
				c.add(list, Finding{Code: CodeHex, In: in, Start: at, End: end}, decoded)
			}
		}
		return
	}
	if base64Pieces(c, list, tok, at, in) {
		return
	}
	if len(tok) >= minEntropyToken && entropy(tok) >= tokenEntropy {
		c.add(list, Finding{Code: CodeHighEntropy, Variant: "token", In: in, Start: at, End: at + len(tok)}, nil)
	}
}

// hashLengths are the lengths in hex digits of common hashes.
var hashLengths = map[int]string{32: "md5", 40: "sha1", 56: "sha224", 64: "sha256", 96: "sha384", 128: "sha512"}

// hexToken reports hex digits in one case with at least one digit and one
// letter: long decimal numbers and words are not hex blocks.
func hexToken(b []byte) bool {
	var digit, lower, upper bool
	for _, ch := range b {
		switch {
		case '0' <= ch && ch <= '9':
			digit = true
		case 'a' <= ch && ch <= 'f':
			lower = true
		case 'A' <= ch && ch <= 'F':
			upper = true
		default:
			return false
		}
	}
	return digit && lower != upper
}

// base64Pieces reports a token that decodes to something readable, or else
// each such piece between slashes, because a slash is both a character of
// Base64 and the separator of a path.
func base64Pieces(c *collector, list *[]*node, tok []byte, at int, in Part) bool {
	if base64Finding(c, list, tok, at, in) {
		return true
	}
	if bytes.IndexByte(tok, '/') < 0 {
		return false
	}
	found := false
	pos := 0
	for piece := range bytes.SplitSeq(tok, []byte("/")) {
		if base64Finding(c, list, piece, at+pos, in) {
			found = true
		}
		pos += len(piece) + 1
	}
	return found
}

func base64Finding(c *collector, list *[]*node, b []byte, at int, in Part) bool {
	if len(bytes.TrimRight(b, "=")) < minBase64 {
		return false
	}
	decoded, ok := decodeBase64(b)
	if !ok {
		return false
	}
	variant := readable(decoded)
	if variant == "" {
		return false
	}
	c.add(list, Finding{Code: CodeBase64, Variant: variant, In: in, Start: at, End: at + len(b)}, decoded)
	return true
}

// decodeBase64 decodes Base64 or Base64url strictly: one alphabet, padding
// that fits the length, and unused bits that are zero. A loose decoder
// would turn every long word into bytes.
func decodeBase64(b []byte) ([]byte, bool) {
	core := bytes.TrimRight(b, "=")
	pad := len(b) - len(core)
	if len(core)%4 == 1 || pad > 2 || pad > 0 && (len(core)+pad)%4 != 0 {
		return nil, false
	}
	// Each decoder refuses the characters of the other alphabet.
	enc := base64.RawStdEncoding
	if bytes.ContainsAny(core, "-_") {
		enc = base64.RawURLEncoding
	}
	out := make([]byte, enc.DecodedLen(len(core)))
	n, err := enc.Strict().Decode(out, core)
	if err != nil {
		return nil, false
	}
	return out[:n], true
}

// signatures are the first bytes of file formats that attackers send
// encoded: archives and executables.
var signatures = []struct {
	magic   string
	variant string
}{
	{"\x1f\x8b", "gzip"}, {"PK\x03\x04", "zip"}, {"\x7fELF", "elf"}, {"\x89PNG", "png"}, {"MZ", "pe"},
}

// readable tells what decoded bytes are worth showing: the variant of a
// known file format, "text" for readable UTF-8, or "" for neither.
func readable(d []byte) string {
	for _, s := range signatures {
		if bytes.HasPrefix(d, []byte(s.magic)) {
			return s.variant
		}
	}
	if printable(d) {
		return "text"
	}
	return ""
}

// printable reports valid UTF-8 whose runes are mostly printable.
func printable(d []byte) bool {
	if !utf8.Valid(d) {
		return false
	}
	runes, ok := 0, 0
	for _, r := range string(d) {
		runes++
		if unicode.IsPrint(r) || r == '\t' || r == '\r' || r == '\n' {
			ok++
		}
	}
	return float64(ok) >= printableShare*float64(runes)
}

// entropy is the Shannon entropy of b in bits per byte.
func entropy(b []byte) float64 {
	var counts [256]int
	for _, ch := range b {
		counts[ch]++
	}
	n := float64(len(b))
	h := 0.0
	for _, k := range counts {
		if k > 0 {
			p := float64(k) / n
			h -= p * math.Log2(p)
		}
	}
	return h
}

// bodyEntropyOf is the entropy of b with the Miller–Madow correction. The
// plain estimate stays well below 8 bits for short random data (about 7.3
// for 256 random bytes), so a fixed threshold would only fire on long
// bodies; the correction adds (K−1)/(2n·ln 2) for K distinct bytes.
func bodyEntropyOf(b []byte) float64 {
	var seen [256]bool
	k := 0
	for _, ch := range b {
		if !seen[ch] {
			seen[ch] = true
			k++
		}
	}
	return entropy(b) + float64(k-1)/(2*float64(len(b))*math.Ln2)
}
