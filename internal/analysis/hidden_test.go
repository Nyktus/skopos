// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// hiddenData is the test data that the web UI checks its marks against.
type hiddenData struct {
	Classes map[string][]string `json:"classes"`
	Cases   []struct {
		Name    string   `json:"name"`
		Text    string   `json:"text"`
		Codes   []string `json:"codes"`
		Decoded *string  `json:"decoded"`
		// Findings is the number of findings of each code, one if absent.
		Findings *int `json:"findings"`
	} `json:"cases"`
}

func loadHidden(t *testing.T) hiddenData {
	t.Helper()
	b, err := os.ReadFile("../../web/src/lib/testdata/hidden-text.json")
	if err != nil {
		t.Fatal(err)
	}
	var d hiddenData
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

var hiddenCodes = []string{CodeTagCharacters, CodeBidiControl, CodeZeroWidth}

// hiddenOf returns the codes of hidden text in r.
func hiddenOf(r Result) []string {
	out := []string{}
	for _, c := range r.Codes {
		if slices.Contains(hiddenCodes, c) {
			out = append(out, c)
		}
	}
	return out
}

// TestHiddenClasses checks every code point against the classes the web UI
// marks, so that the two lists cannot drift apart.
func TestHiddenClasses(t *testing.T) {
	d := loadHidden(t)
	want := map[rune]string{}
	for code, ranges := range d.Classes {
		for _, rg := range ranges {
			lo, hi, _ := strings.Cut(rg, "-")
			a, err1 := strconv.ParseInt(lo, 16, 32)
			b, err2 := strconv.ParseInt(hi, 16, 32)
			if err1 != nil || err2 != nil || a > b {
				t.Fatalf("range %q", rg)
			}
			for r := rune(a); r <= rune(b); r++ {
				want[r] = code
			}
		}
	}
	if len(d.Classes) != len(hiddenCodes) {
		t.Errorf("classes %v, want %v", d.Classes, hiddenCodes)
	}
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if got := hiddenClass(r); got != want[r] {
			t.Fatalf("U+%04X: class %q, want %q", r, got, want[r])
		}
	}
}

// TestHiddenTextCases runs the shared cases in a body, in a header value,
// percent-encoded in a query and inside Base64.
func TestHiddenTextCases(t *testing.T) {
	for _, tc := range loadHidden(t).Cases {
		t.Run(tc.Name, func(t *testing.T) {
			runs := 1
			if tc.Findings != nil {
				runs = *tc.Findings
			}
			check := func(where string, r Result, in Part, runs int) {
				t.Helper()
				if got := hiddenOf(r); !slices.Equal(got, tc.Codes) {
					t.Errorf("%s: codes %v, want %v (%s)", where, got, tc.Codes, codes(r))
				}
				for _, code := range tc.Codes {
					var fs []Finding
					for _, f := range of(r, code) {
						if f.In == in {
							fs = append(fs, f)
						}
					}
					if len(fs) != runs {
						t.Errorf("%s: %d findings of %s in %q, want %d", where, len(fs), code, in, runs)
						continue
					}
					if tc.Decoded != nil && string(fs[0].Decoded) != *tc.Decoded {
						t.Errorf("%s: decoded %q, want %q", where, fs[0].Decoded, *tc.Decoded)
					}
				}
			}
			body := analyze(req("/"), tc.Text)
			check("body", body, InBody, runs)
			for _, f := range body.Findings {
				if slices.Contains(hiddenCodes, f.Code) && !utf8.Valid([]byte(tc.Text[f.Start:f.End])) {
					t.Errorf("finding %s at %d–%d splits a character", f.Code, f.Start, f.End)
				}
			}
			check("header", analyze(req("/", "X-Note: "+tc.Text), ""), InHead, runs)
			// Escaped, the value shows nothing in its raw bytes; the
			// finding covers the value.
			check("query", analyze(req("/?q="+url.QueryEscape(tc.Text)), ""), InHead, 1)
		})
	}
}

func TestHiddenTextInDecodedForms(t *testing.T) {
	// Inside Base64: the decoded bytes are searched.
	text := "user=admin&note=fine \u202e txt.exe and more text"
	r := analyze(req("/"), base64.StdEncoding.EncodeToString([]byte(text)))
	if f := one(t, r, CodeBidiControl); f.In != InDecoded || f.Parent < 0 {
		t.Errorf("bidi in Base64: %+v (%s)", f, codes(r))
	}

	// Tag characters spell what nothing else showed; that text is searched
	// like other decoded bytes.
	hidden := tagsOf("<script>alert(1)</script>")
	r = analyze(req("/"), "Hello"+hidden)
	if f := one(t, r, CodeTagCharacters); string(f.Decoded) != "<script>alert(1)</script>" {
		t.Errorf("decoded %q", f.Decoded)
	}
	if xs := of(r, CodeXSS); len(xs) == 0 || xs[0].In != InDecoded {
		t.Errorf("xss in the hidden text: %s", codes(r))
	}

	// Percent-encoded tag characters carry the text they spell too.
	r = analyze(req("/?q=ok"+url.QueryEscape(tagsOf("hi"))), "")
	if f := one(t, r, CodeTagCharacters); f.In != InHead || string(f.Decoded) != "hi" {
		t.Errorf("escaped tags %+v", f)
	}
	// A zero-width character that the raw bytes show is not reported again
	// for the decoded value.
	r = analyze(req("/?q=ad\u200bmin%41"), "")
	if n := len(of(r, CodeZeroWidth)); n != 1 {
		t.Errorf("%d zero-width findings: %s", n, codes(r))
	}

	// In a form body, the parameters are decoded.
	h, b := post("application/x-www-form-urlencoded", "a=pass%E2%81%A0word")
	if f := one(t, analyze(h, b), CodeZeroWidth); f.In != InBody {
		t.Errorf("form %+v", f)
	}

	// In a decompressed body.
	r = analyzeCoded("POST / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n", zipped(t, []byte(filler+"ad\u200bmin")), false)
	if f := one(t, r, CodeZeroWidth); f.In != InBodyDecompressed {
		t.Errorf("decompressed %+v", f)
	}
}

func tagsOf(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		b.WriteRune(0xE0000 + rune(c))
	}
	return b.String()
}

func TestHiddenTextHostile(t *testing.T) {
	for name, tc := range map[string]struct {
		body  string
		codes []string
		count int
	}{
		// Invalid UTF-8 ends a run; neither neighbor is then printable.
		"invalid inside zero width":  {"a\u200b\xff\u200bb", []string{}, 0},
		"invalid between tags":       {tagsOf("ab") + "\xff" + tagsOf("cd"), []string{CodeTagCharacters}, 2},
		"cut tag at the end":         {"a" + tagsOf("b") + "\xf3\xa0\x81", []string{CodeTagCharacters}, 1},
		"cut bidi at the end":        {"a\xe2\x80", []string{}, 0},
		"flag cut short":             {"\U0001F3F4" + tagsOf("gb"), []string{CodeTagCharacters}, 1},
		"flag at the end alone":      {"x\U0001F3F4", []string{}, 0},
		"NUL around zero width":      {"\x00\u200b\x00", []string{}, 0},
		"overlong form of ZWSP":      {"a\xf0\x82\x80\x8bb", []string{}, 0},
		"surrogate encoded as UTF-8": {"a\xed\xa0\x80b", []string{}, 0},
	} {
		r := analyze(req("/"), tc.body)
		checkResult(t, []byte(req("/")), []byte(tc.body), r)
		if got := hiddenOf(r); !slices.Equal(got, tc.codes) {
			t.Errorf("%s: codes %v, want %v", name, got, tc.codes)
		}
		n := 0
		for _, c := range hiddenCodes {
			n += len(of(r, c))
		}
		if n != tc.count {
			t.Errorf("%s: %d findings, want %d (%s)", name, n, tc.count, codes(r))
		}
	}

	// A MiB of nothing but zero-width characters hides nothing between
	// ASCII and has no finding.
	r := analyze(req("/"), strings.Repeat("\u200b", MaxBodyBytes/3))
	if len(r.Findings) != 0 || len(r.Codes) != 0 {
		t.Errorf("zero width only: %s", codes(r))
	}
}

// Hidden text cannot crowd out other findings: each code has a bounded
// number of findings in a buffer, and bidirectional controls and tag
// characters take places as attack markers, zero-width characters after the
// tokens.
func TestHiddenTextKeepsItsBounds(t *testing.T) {
	hash := "0123456789abcdef0123456789abcdef"
	body := strings.Repeat("a\u200b", 20000) + " " + hash + " " + strings.Repeat("b\u202e", 20000) + "' OR 1=1 --"
	r := analyze(req("/"), body)
	if n := len(of(r, CodeZeroWidth)); n > maxHiddenRuns {
		t.Errorf("%d zero-width findings", n)
	}
	if n := len(of(r, CodeBidiControl)); n != maxHiddenRuns {
		t.Errorf("%d bidi findings, want %d", n, maxHiddenRuns)
	}
	for _, code := range []string{CodeSQLInjection, CodeHash} {
		if len(of(r, code)) == 0 {
			t.Errorf("%s lost its place: %s", code, strings.Join(r.Codes, " "))
		}
	}
	if !slices.Contains(r.Codes, CodeZeroWidth) || !slices.Contains(r.Codes, CodeBidiControl) {
		t.Errorf("codes %v", r.Codes)
	}

	// Beyond the bound of a buffer, the code still counts, and every other
	// buffer has a bound of its own.
	head := req("/", "X-A: "+strings.Repeat("x\u200b", maxHiddenRuns)+"y\u200bz")
	r = analyze(head, "")
	if n := len(of(r, CodeZeroWidth)); n != maxHiddenRuns {
		t.Errorf("%d findings in the head, want %d", n, maxHiddenRuns)
	}

	// Decoded values have the same bound: here each value hides one tag
	// character.
	h, b := post("application/x-www-form-urlencoded", strings.Repeat("a=%F3%A0%81%A1&", 3*maxHiddenRuns)+"q=1'%20OR%201=1--")
	r = analyze(h, b)
	if n := len(of(r, CodeTagCharacters)); n != maxHiddenRuns || len(of(r, CodeSQLInjection)) == 0 {
		t.Errorf("%d tag findings in form values: %v", n, r.Codes)
	}

	// Attack markers of hidden text are kept first when findings are cut.
	var fields []string
	for range MaxFindings {
		fields = append(fields, "X-H: "+hash)
	}
	r = analyze(req("/", fields...), "x\u202ey")
	if len(of(r, CodeBidiControl)) != 1 {
		t.Errorf("bidi lost its place to hashes: %v", r.Codes)
	}
	if !bytes.Contains([]byte(strings.Join(r.Codes, " ")), []byte(CodeBidiControl)) {
		t.Errorf("codes %v", r.Codes)
	}
}
