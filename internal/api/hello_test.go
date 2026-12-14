// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/store"
)

func TestJA4Details(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	const fp = "t13d0302h2_000000000000_000000000000"
	withFP := request(w, []byte("GET / HTTP/1.1\r\n\r\n"), nil)
	withFP.TLS = &store.TLS{Version: 0x0304, CipherSuite: 0x1301, JA4: fp}
	withFP.Hello = &store.ClientHello{
		CipherSuites:     []uint16{0x1a1a, 0x1301, 0xc02b, 0x0016},
		Extensions:       []uint16{0x0000, 0x0010, 0x4469},
		SignatureSchemes: []uint16{0x0403, 0x0901},
	}
	withoutFP := request(w, []byte("GET / HTTP/1.1\r\n\r\n"), nil)
	withoutFP.TLS = &store.TLS{Version: 0x0303, CipherSuite: 0xc02f}
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{withFP, withoutFP}})
	if err != nil {
		t.Fatal(err)
	}

	d, _ := e.detail(ids[0])
	if d.Request.TLS == nil || d.Request.TLS.JA4 == nil || *d.Request.TLS.JA4 != fp {
		t.Fatalf("tls = %+v", d.Request.TLS)
	}
	ch := d.ClientHello
	if ch == nil {
		t.Fatal("no client_hello")
	}
	// Part a comes from the stored fingerprint, the rest from the lists.
	if want := "t13d0302h2_0016,1301,c02b_4469_0403,0901"; ch.JA4R != want {
		t.Errorf("ja4_r = %s, want %s", ch.JA4R, want)
	}
	if want := "t13d0302h2_1301,c02b,0016_0000,0010,4469_0403,0901"; ch.JA4RO != want {
		t.Errorf("ja4_ro = %s, want %s", ch.JA4RO, want)
	}
	if !strings.HasPrefix(ch.JA4O, "t13d0302h2_") || len(ch.JA4O) != 36 {
		t.Errorf("ja4_o = %s", ch.JA4O)
	}
	name := func(c codeJSON) string {
		if c.Name == nil {
			return ""
		}
		return *c.Name
	}
	cs := ch.CipherSuites
	if len(cs) != 4 || !cs[0].GREASE || cs[0].Name != nil || name(cs[1]) != "TLS_AES_128_GCM_SHA256" ||
		name(cs[2]) != "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256" || cs[3].Name != nil || cs[3].GREASE {
		t.Errorf("cipher suites = %+v", cs)
	}
	if ex := ch.Extensions; len(ex) != 3 || name(ex[0]) != "server_name" ||
		name(ex[1]) != "application_layer_protocol_negotiation" || ex[2].Name != nil {
		t.Errorf("extensions = %+v", ex)
	}
	if ss := ch.SignatureSchemes; len(ss) != 2 || name(ss[0]) != "ecdsa_secp256r1_sha256" || ss[1].Name != nil {
		t.Errorf("signature schemes = %+v", ss)
	}

	d, raw := e.detail(ids[1])
	if d.ClientHello != nil || !strings.Contains(raw, `"client_hello":null`) || !strings.Contains(raw, `"ja4":null`) {
		t.Errorf("without a fingerprint: %s", raw)
	}

	var page struct {
		Requests []summaryJSON `json:"requests"`
	}
	e.want(http.StatusOK, http.MethodGet, "/api/requests?ja4="+fp, "", &page)
	if len(page.Requests) != 1 || page.Requests[0].ID != ids[0] {
		t.Errorf("filter by ja4 = %+v", page.Requests)
	}
	for _, q := range []string{
		"ja4=", "ja4=x", "ja4=T13d0302h2_000000000000_000000000000", "ja4=" + fp + "&ja4=" + fp,
		"ja4=t13d0302h2_000000000000_000000000000%27",
	} {
		msg := e.wantError(http.StatusBadRequest, "invalid", http.MethodGet, "/api/requests?"+q, "")
		if strings.Contains(msg, "T13") || strings.Contains(msg, "'") {
			t.Errorf("%s: message repeats input: %s", q, msg)
		}
	}
}
