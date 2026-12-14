// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package ja4

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
)

// reference is the example of the JA4 specification: its lists, with the
// server name and ALPN extensions and GREASE values added in places where
// they must not change the result.
func reference() *Hello {
	return &Hello{
		Lists: Lists{
			CipherSuites: []uint16{
				0x1a1a, 0x1301, 0x1302, 0x1303, 0xc02b, 0xc02f, 0xc02c, 0xc030, 0xcca9, 0xcca8,
				0xc013, 0xc014, 0x009c, 0x009d, 0x002f, 0x0035,
			},
			Extensions: []uint16{
				0x2a2a, 0x0000, 0x0017, 0xff01, 0x000a, 0x000b, 0x0023, 0x0010, 0x0005, 0x000d,
				0x0012, 0x0033, 0x002d, 0x002b, 0x001b, 0x4469, 0x0015, 0xfafa,
			},
			SignatureSchemes: []uint16{0x0403, 0x0804, 0x0401, 0x0503, 0x0805, 0x0501, 0x0806, 0x0601},
		},
		Versions: []uint16{0x3a3a, 0x0304, 0x0303},
		ALPN:     []byte("h2"),
	}
}

func TestReference(t *testing.T) {
	f := Compute(reference())
	if want := "t13d1516h2_8daaf6152771_e5627efa2ab1"; f.JA4 != want {
		t.Errorf("ja4 = %s, want %s", f.JA4, want)
	}
	wantRaw := "t13d1516h2_002f,0035,009c,009d,1301,1302,1303,c013,c014,c02b,c02c,c02f,c030,cca8,cca9_" +
		"0005,000a,000b,000d,0012,0015,0017,001b,0023,002b,002d,0033,4469,ff01_0403,0804,0401,0503,0805,0501,0806,0601"
	if f.Raw != wantRaw {
		t.Errorf("ja4_r = %s\nwant    %s", f.Raw, wantRaw)
	}
	wantRawOr := "t13d1516h2_1301,1302,1303,c02b,c02f,c02c,c030,cca9,cca8,c013,c014,009c,009d,002f,0035_" +
		"0000,0017,ff01,000a,000b,0023,0010,0005,000d,0012,0033,002d,002b,001b,4469,0015_0403,0804,0401,0503,0805,0501,0806,0601"
	if f.RawOr != wantRawOr {
		t.Errorf("ja4_ro = %s\nwant     %s", f.RawOr, wantRawOr)
	}
	if !Valid(f.Orig) || f.Orig[:11] != "t13d1516h2_" || f.Orig == f.JA4 {
		t.Errorf("ja4_o = %s", f.Orig)
	}
	if Fingerprint(reference()) != f.JA4 {
		t.Error("Fingerprint differs from Compute")
	}
}

func TestGREASEIgnored(t *testing.T) {
	plain := reference()
	plain.CipherSuites = slices.DeleteFunc(plain.CipherSuites, IsGREASE)
	plain.Extensions = slices.DeleteFunc(plain.Extensions, IsGREASE)
	plain.Versions = slices.DeleteFunc(plain.Versions, IsGREASE)
	greased := reference()
	greased.SignatureSchemes = append([]uint16{0x0a0a}, greased.SignatureSchemes...)
	greased.CipherSuites = append(greased.CipherSuites, 0xdada)
	if a, b := Compute(plain), Compute(greased); a != b {
		t.Errorf("GREASE changed the forms:\n%+v\n%+v", a, b)
	}
	for _, v := range []uint16{0x0a0a, 0x1a1a, 0x7a7a, 0xfafa} {
		if !IsGREASE(v) {
			t.Errorf("%#04x is GREASE", v)
		}
	}
	for _, v := range []uint16{0x0a1a, 0x0b0b, 0x0aaa, 0xaa0a, 0x0000, 0x1301} {
		if IsGREASE(v) {
			t.Errorf("%#04x is not GREASE", v)
		}
	}
}

func TestPartA(t *testing.T) {
	many := make([]uint16, 150)
	for i := range many {
		many[i] = uint16(i + 1)
	}
	cases := []struct {
		name string
		h    Hello
		want string
	}{
		{"empty", Hello{}, "t00i000000"},
		{"TLS 1.2 without supported_versions", Hello{Versions: []uint16{0x0303, 0x0302, 0x0301}}, "t12i000000"},
		{"TLS 1.0", Hello{Versions: []uint16{0x0301}}, "t10i000000"},
		{"TLS 1.1", Hello{Versions: []uint16{0x0302}}, "t11i000000"},
		{"SSL 3", Hello{Versions: []uint16{0x0300}}, "ts3i000000"},
		{"SSL 2", Hello{Versions: []uint16{0x0002}}, "ts2i000000"},
		{"DTLS code points", Hello{Versions: []uint16{0xfefd}}, "td2i000000"},
		{"unknown version", Hello{Versions: []uint16{0x0305}}, "t00i000000"},
		{"only GREASE versions", Hello{Versions: []uint16{0x0a0a}}, "t00i000000"},
		{"server name", Hello{Lists: Lists{Extensions: []uint16{0x0000}}}, "t00d000100"},
		{"counts capped", Hello{Lists: Lists{CipherSuites: many, Extensions: many}}, "t00i999900"},
		{"counts without GREASE", Hello{Lists: Lists{CipherSuites: []uint16{0x0a0a, 1}, Extensions: []uint16{0x1a1a}}}, "t00i010000"},
	}
	for _, c := range cases {
		if got := PartA(&c.h); got != c.want {
			t.Errorf("%s: part a = %s, want %s", c.name, got, c.want)
		}
	}
}

// TestALPN follows the examples of the specification.
func TestALPN(t *testing.T) {
	cases := map[string]string{
		"":                       "00",
		"h2":                     "h2",
		"http/1.1":               "h1",
		"h":                      "hh",
		"H2":                     "H2",
		"\xab":                   "ab",
		" ":                      "20",
		" a":                     "21",
		"a ":                     "60",
		"0\xab":                  "3b",
		"0\xab\xcd1":             "01",
		"\x00":                   "00",
		"\xff\x00":               "f0",
		"<script>":               "3e",
		"\x1b[31m":               "1d",
		strings.Repeat("x", 255): "xx",
	}
	for in, want := range cases {
		var p []byte
		if in != "" {
			p = []byte(in)
		}
		if got := alpnCode(p); got != want {
			t.Errorf("alpn %q = %s, want %s", in, got, want)
		}
	}
}

func TestEmptyLists(t *testing.T) {
	f := Compute(&Hello{Versions: []uint16{0x0304}})
	if want := "t13i000000_000000000000_000000000000"; f.JA4 != want || f.Orig != want {
		t.Errorf("forms = %+v, want %s", f, want)
	}
	if want := "t13i000000__"; f.Raw != want || f.RawOr != want {
		t.Errorf("raw forms = %q, %q, want %q", f.Raw, f.RawOr, want)
	}
	// Only the server name and ALPN extensions: part c of ja4 has nothing to
	// hash, that of ja4_o does.
	f = Compute(&Hello{Lists: Lists{Extensions: []uint16{0x0010, 0x0000}}})
	if !strings.HasSuffix(f.JA4, "_000000000000") || strings.HasSuffix(f.Orig, "_000000000000") {
		t.Errorf("forms = %+v", f)
	}
}

// TestNoSignatureSchemes: part c then ends without an underscore.
func TestNoSignatureSchemes(t *testing.T) {
	f := Compute(&Hello{Lists: Lists{CipherSuites: []uint16{0x1301}, Extensions: []uint16{0x000a, 0x0005}}})
	if want := "t00i010200_1301_0005,000a"; f.Raw != want {
		t.Errorf("ja4_r = %s, want %s", f.Raw, want)
	}
	if f.JA4[24:] != hash("0005,000a") {
		t.Errorf("part c = %s, want the hash of the extensions alone", f.JA4[24:])
	}
}

func TestFormsOf(t *testing.T) {
	h := reference()
	if got, want := FormsOf(PartA(h), &h.Lists), Compute(h); got != want {
		t.Errorf("FormsOf = %+v, want %+v", got, want)
	}
}

// TestInputUnchanged: the lists of the caller keep their order.
func TestInputUnchanged(t *testing.T) {
	h := reference()
	before := slices.Clone(h.CipherSuites)
	beforeExt := slices.Clone(h.Extensions)
	Compute(h)
	if !slices.Equal(h.CipherSuites, before) || !slices.Equal(h.Extensions, beforeExt) {
		t.Error("Compute changed its input")
	}
}

func TestValid(t *testing.T) {
	good := []string{
		"t13d1516h2_8daaf6152771_e5627efa2ab1",
		"t00i000000_000000000000_000000000000",
		"ts3i9999H2_000000000000_000000000000",
		"qd2d0101ab_0123456789ab_cdef01234567",
	}
	for _, s := range good {
		if !Valid(s) {
			t.Errorf("%q is valid", s)
		}
	}
	bad := []string{
		"",
		"t13d1516h2_8daaf6152771_e5627efa2ab",
		"t13d1516h2_8daaf6152771_e5627efa2ab12",
		"x13d1516h2_8daaf6152771_e5627efa2ab1",
		"t14d1516h2_8daaf6152771_e5627efa2ab1",
		"t13x1516h2_8daaf6152771_e5627efa2ab1",
		"t13d15a6h2_8daaf6152771_e5627efa2ab1",
		"t13d1516h-_8daaf6152771_e5627efa2ab1",
		"t13d1516h2-8daaf6152771_e5627efa2ab1",
		"t13d1516h2_8DAAF6152771_e5627efa2ab1",
		"t13d1516h2_8daaf615277g_e5627efa2ab1",
		"t13d1516h2_8daaf6152771_e5627efa2ab\x00",
		"t13d1516h2_8daaf6152771_e5627efa2a\xc3\xa4",
		"t13d1516h2_8daaf6152771'e5627efa2ab1",
	}
	for _, s := range bad {
		if Valid(s) {
			t.Errorf("%q is not valid", s)
		}
	}
}

// helloFrom turns fuzz input into a Hello: four lists of 16-bit values and
// an application protocol.
func helloFrom(data []byte) *Hello {
	var lists [4][]uint16
	for i := range lists {
		if len(data) < 1 {
			break
		}
		n := min(int(data[0]), (len(data)-1)/2)
		data = data[1:]
		for range n {
			lists[i] = append(lists[i], binary.BigEndian.Uint16(data))
			data = data[2:]
		}
	}
	h := &Hello{
		Lists:    Lists{CipherSuites: lists[0], Extensions: lists[1], SignatureSchemes: lists[2]},
		Versions: lists[3],
	}
	if len(data) > 0 {
		h.ALPN = bytes.Clone(data)
	}
	return h
}

func FuzzCompute(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{2, 0x13, 0x01, 0x0a, 0x0a, 1, 0x00, 0x00, 1, 0x04, 0x03, 1, 0x03, 0x04, 'h', '2'})
	f.Add(bytes.Repeat([]byte{0xff}, 600))
	f.Fuzz(func(t *testing.T, data []byte) {
		h := helloFrom(data)
		f := Compute(h)
		for _, s := range []string{f.JA4, f.Orig} {
			if !Valid(s) {
				t.Fatalf("invalid fingerprint %q", s)
			}
		}
		a := PartA(h)
		for _, s := range []string{f.JA4, f.Raw, f.Orig, f.RawOr} {
			if !strings.HasPrefix(s, a+"_") {
				t.Fatalf("form %q does not start with part a %q", s, a)
			}
		}
		if FormsOf(a, &h.Lists) != f {
			t.Fatal("FormsOf differs from Compute")
		}
		// The raw forms hold only part a, hexadecimal digits, commas and
		// underscores: nothing of the input reaches them as text.
		for _, c := range []byte(f.Raw[11:] + f.RawOr[11:]) {
			if !strings.ContainsRune("0123456789abcdef,_", rune(c)) {
				t.Fatalf("raw form holds %q", c)
			}
		}
	})
}
