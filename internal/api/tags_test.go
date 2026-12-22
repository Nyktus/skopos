// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/store"
)

var update = flag.Bool("update", false, "write the shared test data of the tags")

// untagged are the codes that belong to no tag: the parts of a token, which
// stand inside the finding of the token and carry its tag.
var untagged = []string{"jwt_header", "jwt_payload"}

// analysisCodes reads the values of the constants named Code… in package
// analysis, so that a new code cannot miss its tag.
func analysisCodes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../analysis/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, id := range vs.Names {
					if !strings.HasPrefix(id.Name, "Code") || i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						v, _ := strconv.Unquote(lit.Value)
						codes = append(codes, v)
					}
				}
			}
		}
	}
	if len(codes) < 20 {
		t.Fatalf("found only %v", codes)
	}
	return codes
}

// anomalyCodes reads the codes that anomaliesOf writes: its string literals
// of the form of a code with an underscore.
func anomalyCodes(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "detail.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	code := regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)+$`)
	var codes []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "anomaliesOf" {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, _ := strconv.Unquote(lit.Value); code.MatchString(v) && !slices.Contains(codes, v) {
					codes = append(codes, v)
				}
			}
			return true
		})
	}
	if len(codes) < 20 {
		t.Fatalf("found only %v", codes)
	}
	return codes
}

// TestTagTable: every code the analysis and the anomalies know belongs to
// exactly one tag, of its own kind, or is listed in untagged; the table names
// no code that does not exist.
func TestTagTable(t *testing.T) {
	findings, anomalies := analysisCodes(t), anomalyCodes(t)
	owner := map[string]string{}
	for _, tg := range tags {
		if len(tg.Findings)+len(tg.Anomalies) == 0 {
			t.Errorf("tag %s has no codes", tg.ID)
		}
		for kind, list := range map[string][]string{"finding": tg.Findings, "anomaly": tg.Anomalies} {
			known := findings
			if kind == "anomaly" {
				known = anomalies
			}
			for _, c := range list {
				key := kind + ":" + c
				if prev, ok := owner[key]; ok {
					t.Errorf("%s is in %s and %s", key, prev, tg.ID)
				}
				owner[key] = tg.ID
				if !slices.Contains(known, c) {
					t.Errorf("tag %s names the %s %s, which does not exist", tg.ID, kind, c)
				}
			}
		}
	}
	for _, c := range findings {
		if _, ok := owner["finding:"+c]; !ok && !slices.Contains(untagged, c) {
			t.Errorf("finding %s has no tag", c)
		}
	}
	for _, c := range anomalies {
		if _, ok := owner["anomaly:"+c]; !ok {
			t.Errorf("anomaly %s has no tag", c)
		}
	}
	for _, c := range untagged {
		if !slices.Contains(findings, c) {
			t.Errorf("untagged %s is no code", c)
		}
	}
}

// TestTagIDsShared writes or checks the IDs of the tags in their order for
// the tests of the web UI: go test ./internal/api -run TestTagIDsShared -update.
func TestTagIDsShared(t *testing.T) {
	const path = "../../web/src/lib/testdata/tags.json"
	ids := make([]string, len(tags))
	for i, tg := range tags {
		ids[i] = tg.ID
	}
	want, err := json.MarshalIndent(struct {
		About string   `json:"about"`
		Tags  []string `json:"tags"`
	}{"The IDs of the tags in their order, as the server defines them. Written by go test ./internal/api -run TestTagIDsShared -update; the tests of the web UI read it.", ids}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *update {
		if err := os.WriteFile(path, want, 0o644); err != nil { //nolint:gosec // G306: a tracked source file, read by everyone
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the table of tags; run the test with -update", path)
	}
}

func TestTagsOf(t *testing.T) {
	for _, tc := range []struct {
		findings, anomalies, want []string
	}{
		{nil, nil, []string{}},
		{[]string{"base64", "xss"}, nil, []string{"injection", "encoded"}},
		// The order is that of the table, whatever the order of the codes.
		{[]string{"hash", "zero_width", "scanner_user_agent"}, []string{"bare_lf"}, []string{"scanner", "hidden_text", "malformed", "encoded"}},
		// A code counts only in its own kind.
		{nil, []string{"xss"}, []string{}},
		{[]string{"jwt_header", "jwt_payload"}, nil, []string{}},
		{[]string{"analysis_failed"}, []string{"body_truncated"}, []string{"incomplete"}},
	} {
		if got := tagsOf(tc.findings, tc.anomalies); !slices.Equal(got, tc.want) {
			t.Errorf("tagsOf(%v, %v) = %v, want %v", tc.findings, tc.anomalies, got, tc.want)
		}
	}
}

func TestTagFilter(t *testing.T) {
	e := newEnv(t)
	a, b := e.createGroup("/a"), e.createGroup("/b")
	wa, _ := e.st.StartGroup(t.Context(), a.ID)
	wb, _ := e.st.StartGroup(t.Context(), b.ID)
	ids := e.writeBodies(wa,
		// injection
		[2]string{"GET /?id=1%27%20OR%201=1-- HTTP/1.1\r\nHost: x\r\n\r\n", ""},
		// injection, scanner
		[2]string{"GET /?q=<script>alert(1)</script> HTTP/1.1\r\nUser-Agent: sqlmap/1.7\r\n\r\n", ""},
		// scanner, encoded
		[2]string{"GET / HTTP/1.1\r\nUser-Agent: Nuclei\r\nX-Sum: 0123456789abcdef0123456789abcdef\r\n\r\n", ""},
	)
	ids = append(ids, e.writeBodies(wb,
		// injection, scanner, malformed
		[2]string{"GET /?a=<script>x HTTP/1.1\nUser-Agent: Nikto\n\n", ""},
		// nothing
		[2]string{"GET /plain HTTP/1.1\r\nHost: x\r\n\r\n", ""},
	)...)
	e.indexAll()
	// Written after the pass: no codes yet, so no tags.
	late := e.writeBodies(wb, [2]string{"GET /?q=<script>alert(1)</script> HTTP/1.1\r\n\r\n", ""})[0]

	var page listPage
	e.want(http.StatusOK, http.MethodGet, "/api/requests", "", &page)
	byID := map[int64]summaryJSON{}
	for _, r := range page.Requests {
		byID[r.ID] = r
	}
	for id, want := range map[int64][]string{
		ids[0]: {"injection"},
		ids[1]: {"injection", "scanner"},
		ids[2]: {"scanner", "encoded"},
		ids[3]: {"injection", "scanner", "malformed"},
		ids[4]: {},
		late:   {},
	} {
		if got := byID[id].Tags; !slices.Equal(got, want) {
			t.Errorf("tags of %d = %v, want %v (findings %v, anomalies %v)", id, got, want, byID[id].Findings, byID[id].Anomalies)
		}
	}
	if d, raw := e.detail(ids[3]); !slices.Equal(d.Request.Tags, []string{"injection", "scanner", "malformed"}) || !strings.Contains(raw, `"tags":[`) {
		t.Errorf("detail tags %v", d.Request.Tags)
	}
	if _, raw := e.detail(late); !strings.Contains(raw, `"tags":[]`) {
		t.Errorf("detail of a request without index: %s", raw)
	}

	all := make([]string, len(tags))
	for i, tg := range tags {
		all[i] = tg.ID
	}
	for query, want := range map[string][]int64{
		"tag=injection":                        {ids[3], ids[1], ids[0]},
		"tag=scanner":                          {ids[3], ids[2], ids[1]},
		"tag=injection,scanner":                {ids[3], ids[1]},
		"tag=scanner,injection":                {ids[3], ids[1]},
		"tag=injection,scanner,malformed":      {ids[3]},
		"tag=" + strings.Join(all, ","):        {},
		"tag=weak_tls":                         {},
		"tag=injection&group=" + itoa(a.ID):    {ids[1], ids[0]},
		"tag=scanner&finding=hash":             {ids[2]},
		"tag=injection&anomaly=bare_lf":        {ids[3]},
		"tag=scanner&q=nuclei":                 {ids[2]},
		"tag=injection&before=" + itoa(ids[1]): {ids[0]},
	} {
		if got := e.listIDs(query); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", query, got, want)
		}
	}

	for _, query := range []string{
		"tag=", "tag=unknown", "tag=Injection", "tag=INJECTION", "tag=injection,injection", "tag=injection,",
		"tag=,injection", "tag=injection%2C%20scanner", "tag=%20injection", "tag=injection&tag=scanner",
		"tag=" + url.QueryEscape("injection'"), "tag=" + strings.Repeat("a", 5000),
	} {
		msg := e.wantError(http.StatusBadRequest, "invalid", http.MethodGet, "/api/requests?"+query, "")
		if strings.Contains(msg, "Injection") || strings.Contains(msg, "'") || strings.Contains(msg, "aaaa") {
			t.Errorf("%s: message %q repeats the input", query, msg)
		}
	}
}

// TestConnectionFindings: the TLS parameters and the trust of the peer reach
// the analysis, a request that did not parse has its anomaly, and both show
// as tags.
func TestConnectionFindings(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	old := request(w, []byte("GET / HTTP/1.1\r\nHost: a\r\n\r\n"), nil)
	old.TLS = &store.TLS{Version: tls.VersionTLS10, CipherSuite: tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA}
	modern := request(w, []byte("GET / HTTP/1.1\r\nHost: a\r\n\r\n"), nil)
	modern.TLS = &store.TLS{Version: tls.VersionTLS13, CipherSuite: tls.TLS_AES_128_GCM_SHA256}
	direct := request(w, []byte("GET / HTTP/1.1\r\nX-Forwarded-For: 203.0.113.9\r\nX-Original-URL: /admin\r\n\r\n"), nil)
	believed := request(w, []byte("GET / HTTP/1.1\r\nX-Forwarded-For: 203.0.113.9\r\n\r\n"), nil)
	believed.PeerAddr, believed.ClientAddr = "10.0.0.5:4711", "203.0.113.9"
	believed.Proxy = &store.Proxy{Header: "x-forwarded-for"}
	rejected := request(w, []byte("GET / HTTP/1.1\r\nHost: a\r\n\r\n"), nil)
	rejected.ParseError = "request_rejected"
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{old, modern, direct, believed, rejected}})
	if err != nil {
		t.Fatal(err)
	}
	e.indexAll()

	codesOf := func(d detailJSON) string {
		var cs []string
		for _, f := range d.Findings {
			cs = append(cs, f.Code+"/"+f.Variant)
		}
		for _, a := range d.Anomalies {
			cs = append(cs, a.Code)
		}
		return strings.Join(cs, " ")
	}
	for i, tc := range []struct {
		codes string
		tags  []string
	}{
		{"tls_old_version/tls1_0 tls_weak_cipher/3des", []string{"weak_tls"}},
		{"", []string{}},
		{"forwarding_untrusted/x-forwarded-for override_header/x-original-url", []string{"header_spoofing"}},
		{"", []string{}},
		{"request_rejected", []string{"malformed"}},
	} {
		d, _ := e.detail(ids[i])
		if got := codesOf(d); got != tc.codes {
			t.Errorf("request %d: codes %q, want %q", i, got, tc.codes)
		}
		if !slices.Equal(d.Request.Tags, tc.tags) {
			t.Errorf("request %d: tags %v, want %v", i, d.Request.Tags, tc.tags)
		}
	}
	// A finding about the connection has no place in the bytes.
	d, raw := e.detail(ids[0])
	if d.Findings[0].Range != nil || !strings.Contains(raw, `"range":null`) {
		t.Errorf("finding %+v", d.Findings[0])
	}
}
