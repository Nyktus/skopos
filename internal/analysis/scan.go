// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"slices"

	"github.com/Koebes26/skopos/internal/decompress"
	"github.com/Koebes26/skopos/internal/rawhttp"
)

// scope says which detectors look at a buffer.
type scope int

const (
	scopeHead scope = iota
	scopeBody
	scopeDecoded
)

// scan runs the detectors of a scope over b and adds what they find. The
// markers of attacks come first, so that the limit of collected findings
// cannot crowd them out with tokens or zero-width characters.
func scan(c *collector, list *[]*node, b []byte, in Part, sc scope, cl claims) {
	dets := commonDetectors
	if sc == scopeHead {
		dets = headDetectors
	}
	scanPatterns(c, list, b, 0, in, dets)
	scanHidden(c, list, b, in, true)
	scanTokens(c, list, b, in, cl)
	scanHidden(c, list, b, in, false)
}

// scanPatterns runs detectors over b, whose offsets start at base in the
// part. A template marker inside a Log4j lookup is left out.
func scanPatterns(c *collector, list *[]*node, b []byte, base int, in Part, dets []detector) {
	var lookups claims
	for _, d := range dets {
		d.find(b, func(s, e int, variant string) {
			switch d.code {
			case CodeLog4Shell:
				lookups = append(lookups, [2]int{s, e})
			case CodeTemplate:
				if lookups.overlaps(s, e) {
					return
				}
			}
			c.add(list, Finding{Code: d.code, Variant: variant, In: in, Start: base + s, End: base + e}, nil)
		})
	}
}

// analyzeHead finds patterns in the head: tokens and attack markers in its
// raw bytes, a scanner in the User-Agent field, probe paths in the path, and
// attack markers that only show once a value is percent-decoded.
func analyzeHead(c *collector, list *[]*node, head []byte, h *rawhttp.Head) {
	cl := basicAuth(c, list, h)
	scan(c, list, head, InHead, scopeHead, cl)
	for i := range h.Fields {
		f := &h.Fields[i]
		if f.NoColon || f.ValueStart < 0 || !equalFold(f.Name, "user-agent") {
			continue
		}
		if s, e, name, ok := scannerIn(f.Value); ok {
			c.add(list, Finding{Code: CodeScannerAgent, Variant: name, In: InHead, Start: f.ValueStart + s, End: f.ValueStart + e}, nil)
		}
	}
	values := headValues(h)
	for _, v := range values {
		if v.path {
			scanPatterns(c, list, head[v.start:v.end], v.start, InHead, pathOnly)
		}
	}
	decodedValues(c, list, head, InHead, values, headDetectors)
}

// analyzeBody finds patterns in a body; in a form body also in its values
// once they are percent-decoded. compressed says that the body is known to be
// compressed, which explains a high entropy of all of it.
func analyzeBody(c *collector, list *[]*node, body []byte, in Part, h *rawhttp.Head, compressed bool) {
	if !compressed && len(body) >= minEntropyBody && bodyEntropyOf(body) >= bodyEntropy {
		c.add(list, Finding{Code: CodeHighEntropy, Variant: "body", In: in, Start: 0, End: len(body)}, nil)
	}
	scan(c, list, body, in, scopeBody, nil)
	if ct, ok := h.Get("Content-Type"); ok && bytes.HasPrefix(lowerASCII(bytes.TrimSpace(ct)), []byte("application/x-www-form-urlencoded")) {
		params, _ := rawhttp.Form(body)
		decodedValues(c, list, body, in, paramValues(params, 0, true), commonDetectors)
	}
}

// unpacked reports a body that was decompressed as far as its data and the
// limits go. Data that breaks off or is followed by something else does not
// explain the whole body.
func unpacked(d *decompress.Result) bool {
	return d != nil && d.Undone > 0 && (d.Reason == decompress.None || d.Reason.Limited())
}

// analyzeDecompressed finds patterns in a body without its content codings,
// and reports how much it expands. bodyIn is the part that was decompressed.
func analyzeDecompressed(c *collector, list *[]*node, d *decompress.Result, bodyIn Part, h *rawhttp.Head) {
	if d == nil {
		return
	}
	if d.Largest() >= minBombOutput && d.Ratio() >= bombRatio {
		c.add(list, Finding{Code: CodeCompressionRatio, In: bodyIn, Start: 0, End: d.Stages[0].In}, nil)
	}
	if d.Reason == decompress.OutputLimit || d.Reason == decompress.InputLimit {
		c.add(list, Finding{Code: CodePartial, In: InBodyDecompressed, Start: len(d.Data), End: len(d.Data)}, nil)
	}
	if len(d.Data) > 0 {
		analyzeBody(c, list, d.Data, InBodyDecompressed, h, false)
	}
}

// basicAuth decodes the credentials of Basic authentication, whatever they
// look like: user name and password are what an analyst wants to see.
func basicAuth(c *collector, list *[]*node, h *rawhttp.Head) claims {
	var cl claims
	for i := range h.Fields {
		f := &h.Fields[i]
		if f.NoColon || f.ValueStart < 0 || !equalFold(f.Name, "authorization") && !equalFold(f.Name, "proxy-authorization") {
			continue
		}
		v := f.Value
		if len(v) < 7 || !equalFold(v[:6], "basic ") {
			continue
		}
		lead := 6
		for lead < len(v) && (v[lead] == ' ' || v[lead] == '\t') {
			lead++
		}
		cred := v[lead:]
		decoded, err := base64.StdEncoding.DecodeString(string(cred))
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(string(cred))
		}
		if err != nil || len(cred) == 0 {
			continue
		}
		s := f.ValueStart + lead
		if cl.overlaps(s, s+len(cred)) {
			continue
		}
		c.add(list, Finding{Code: CodeBase64, Variant: "basic_auth", In: InHead, Start: s, End: s + len(cred)}, decoded)
		cl.add(s, s+len(cred))
	}
	return cl
}

// value is a piece of a part that a sender may have percent-encoded.
type value struct {
	start, end int
	// plus means that "+" stands for a space, as in a query.
	plus bool
	// path marks the path of the target, where probe paths are looked for.
	path bool
}

// headValues lists the path, the query parameters, the header values and
// the cookies of a head. Folded values are left out: they are not a piece
// of the head, and their raw lines are searched with the rest of it.
func headValues(h *rawhttp.Head) []value {
	var vs []value
	if h.Target != nil {
		start := h.Line + len(h.Method) + 1
		path := h.Target
		if q := bytes.IndexByte(path, '?'); q >= 0 {
			path = path[:q]
		}
		vs = append(vs, value{start: start, end: start + len(path), path: true})
		query, _ := rawhttp.Query(h.Target)
		vs = append(vs, paramValues(query, start, true)...)
	}
	for i := range h.Fields {
		f := &h.Fields[i]
		if f.NoColon || f.ValueStart < 0 || equalFold(f.Name, "cookie") {
			continue
		}
		vs = append(vs, value{start: f.ValueStart, end: f.ValueStart + len(f.Value)})
	}
	cookies, _ := rawhttp.Cookies(h)
	vs = append(vs, paramValues(cookies, 0, false)...)
	return vs
}

// paramValues lists the names and values of parameters whose offsets count
// from base.
func paramValues(ps []rawhttp.Param, base int, plus bool) []value {
	var vs []value
	for _, p := range ps {
		if p.Start < 0 {
			continue
		}
		vs = append(vs, value{start: base + p.Start, end: base + p.Start + len(p.Name), plus: plus})
		if p.HasValue {
			vs = append(vs, value{start: base + p.ValueStart, end: base + p.ValueStart + len(p.Value), plus: plus})
		}
	}
	return vs
}

// decodedValues reports percent encodings that hide something, and the
// attack markers that show only in the decoded form of a value. Such a
// finding covers the raw value and carries its decoded bytes; a marker
// that the raw bytes show already is not reported twice.
func decodedValues(c *collector, list *[]*node, b []byte, in Part, values []value, dets []detector) {
	raw := map[string]claims{}
	for _, n := range *list {
		if n.f.In == in {
			raw[n.f.Code] = append(raw[n.f.Code], [2]int{n.f.Start, n.f.End})
		}
	}
	for code := range raw {
		cl := raw[code]
		sortClaims(cl)
		raw[code] = mergeClaims(cl)
	}
	hidden := map[string]int{}
	for _, v := range values {
		rawValue := b[v.start:v.end]
		if bytes.IndexByte(rawValue, '%') < 0 {
			continue
		}
		once, _ := rawhttp.Unescape(rawValue, v.plus)
		if bytes.Equal(once, rawValue) {
			continue
		}
		forms := [][]byte{once}
		if twice, _ := rawhttp.Unescape(once, false); !bytes.Equal(twice, once) {
			forms = append(forms, twice)
		}
		final := forms[len(forms)-1]
		if variant := percentVariant(rawValue); variant != "" {
			if n := c.add(list, Finding{Code: CodePercentEncoding, Variant: variant, In: in, Start: v.start, End: v.end}, final); n != nil {
				n.noScan = true
			}
		}
		// A path that ends in ".." shows in its raw bytes already, whatever
		// escapes spell the dots; a probe path may not.
		vdets := dets
		if v.path {
			vdets = append(append([]detector{}, dets...), probePath)
		}
		// A lookup in the raw bytes covers the value already; a template
		// marker inside it is left out, as in the raw bytes.
		lookup := raw[CodeLog4Shell].overlaps(v.start, v.end)
		for _, d := range vdets {
			if raw[d.code].overlaps(v.start, v.end) || d.code == CodeTemplate && lookup {
				continue
			}
			for _, form := range forms {
				variant, ok := firstMatch(d, form)
				if !ok {
					continue
				}
				if d.code == CodeLog4Shell {
					lookup = true
				}
				if n := c.add(list, Finding{Code: d.code, Variant: variant, In: in, Start: v.start, End: v.end}, form); n != nil {
					n.noScan = true
				}
				break
			}
		}
		hiddenInValue(c, list, in, v, forms, raw, hidden)
	}
}

// hiddenInValue reports hidden text that shows only in the decoded forms
// of a value. Tag characters carry the text they spell, which nothing has
// searched yet; the other codes carry the decoded value. counts holds the
// findings of each code in the buffer so far, which maxHiddenRuns bounds as
// in the raw bytes.
func hiddenInValue(c *collector, list *[]*node, in Part, v value, forms [][]byte, raw map[string]claims, counts map[string]int) {
	seen := map[string]bool{}
	for _, form := range forms {
		for _, h := range firstHidden(form) {
			if seen[h.code] || raw[h.code].overlaps(v.start, v.end) {
				continue
			}
			seen[h.code] = true
			if counts[h.code] >= maxHiddenRuns {
				c.note(h.code)
				continue
			}
			counts[h.code]++
			if h.code == CodeTagCharacters {
				c.add(list, Finding{Code: h.code, In: in, Start: v.start, End: v.end}, h.decoded)
				continue
			}
			if n := c.add(list, Finding{Code: h.code, In: in, Start: v.start, End: v.end}, form); n != nil {
				n.noScan = true
			}
		}
	}
}

// firstMatch runs a detector until its first match.
func firstMatch(d detector, b []byte) (variant string, ok bool) {
	d.find(b, func(_, _ int, v string) {
		if !ok {
			variant, ok = v, true
		}
	})
	return variant, ok
}

// percentVariant tells whether the percent escapes of a raw value hide
// something: "double" for an escaped percent sign that starts another
// escape, "control" for escaped control characters such as NUL, and
// "unreserved" for escaped letters, digits or "-._~", which never need an
// escape and are escaped to get past a filter. Escapes of reserved
// characters, such as a space or a slash, are ordinary and not reported;
// the decoded query parameters are part of the structure already.
func percentVariant(v []byte) string {
	double, control, unreserved := false, false, false
	for i := 0; i+2 < len(v); i++ {
		if v[i] != '%' || !isHex(v[i+1]) || !isHex(v[i+2]) {
			continue
		}
		ch := unhex(v[i+1])<<4 | unhex(v[i+2])
		switch {
		case ch == '%' && i+4 < len(v) && isHex(v[i+3]) && isHex(v[i+4]):
			double = true
		case ch < 0x20 || ch == 0x7f:
			control = true
		case 'a' <= ch && ch <= 'z' || 'A' <= ch && ch <= 'Z' || '0' <= ch && ch <= '9' || ch == '-' || ch == '.' || ch == '_' || ch == '~':
			unreserved = true
		}
		i += 2
	}
	switch {
	case double:
		return "double"
	case control:
		return "control"
	case unreserved:
		return "unreserved"
	default:
		return ""
	}
}

func sortClaims(cl claims) {
	slices.SortFunc(cl, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
}

// mergeClaims joins overlapping ranges, so that overlaps can search them.
func mergeClaims(cl claims) claims {
	out := cl[:0]
	for _, r := range cl {
		if n := len(out); n > 0 && r[0] < out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], r[1])
			continue
		}
		out = append(out, r)
	}
	return out
}

func isHex(ch byte) bool {
	return '0' <= ch && ch <= '9' || 'a' <= ch && ch <= 'f' || 'A' <= ch && ch <= 'F'
}

func unhex(ch byte) byte {
	switch {
	case ch <= '9':
		return ch - '0'
	case ch <= 'F':
		return ch - 'A' + 10
	default:
		return ch - 'a' + 10
	}
}

// equalFold compares ASCII letters without case and every other byte
// exactly, as rawhttp does.
func equalFold(b []byte, s string) bool {
	if len(b) != len(s) {
		return false
	}
	for i := range b {
		x, y := b[i], s[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
