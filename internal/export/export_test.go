// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package export

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"net/http"
	"os/exec" //nolint:depguard // only this test runs a shell, to prove the quoting against a real one
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// input builds the Input of a request as the API does; chunked decodes the
// body from its chunked framing.
func input(head, body string, chunked bool) Input {
	h := rawhttp.ParseHead([]byte(head))
	in := Input{
		Request: store.Request{
			RequestSummary: store.RequestSummary{
				ID: 7, ReceivedAt: time.UnixMicro(1765000000123456), PeerAddr: "192.0.2.1:4711",
				HeadSize: int64(len(head)), BodySize: int64(len(body)), BodySizeExact: true, BodyStored: int64(len(body)),
				ResponseStatus: 404,
			},
			Head: []byte(head), Body: []byte(body),
		},
		Head: &h,
	}
	if chunked {
		c := rawhttp.DecodeChunked(in.Request.Body)
		in.Chunked = &c
	}
	return in
}

// words splits a command the way a POSIX shell does for the only syntax a
// command may use: words of letters, digits, hyphens and dots, single
// quotes, and \' between them. Anything else outside quotes fails the
// test, because a shell would give it a meaning.
func words(t *testing.T, cmd []byte) [][]byte {
	t.Helper()
	var out [][]byte
	var word []byte
	inWord := false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == ' ':
			if inWord {
				out = append(out, word)
			}
			word, inWord = nil, false
		case c == '\'':
			end := bytes.IndexByte(cmd[i+1:], '\'')
			if end < 0 {
				t.Fatalf("unterminated quote in %q", cmd)
			}
			word = append(word, cmd[i+1:i+1+end]...)
			inWord = true
			i += end + 1
		case c == '\\' && i+1 < len(cmd) && cmd[i+1] == '\'':
			word = append(word, '\'')
			inWord = true
			i++
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '.':
			word = append(word, c)
			inWord = true
		default:
			t.Fatalf("unquoted %q at %d in %q", c, i, cmd)
		}
	}
	if inWord {
		out = append(out, word)
	}
	return out
}

// shellWords runs the command in a real POSIX shell, with curl replaced by
// a function that prints its arguments, and returns them.
func shellWords(t *testing.T, cmd []byte) [][]byte {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	script := `curl() { for a in "$@"; do printf '%s\0' "$a"; done; }; ` + string(cmd)
	out, err := exec.CommandContext(ctx, sh, "-c", script).Output() //nolint:gosec // G204: the test's own commands
	if err != nil {
		t.Fatalf("sh: %v", err)
	}
	args := bytes.Split(out, []byte{0})
	return append([][]byte{[]byte("curl")}, args[:len(args)-1]...)
}

func TestQuoteSurvivesAShell(t *testing.T) {
	values := []string{
		"plain", "", "'", "''", "a'b", `\'`, "$(touch /tmp/skopos-pwned)", "`id`", "${HOME}", "$HOME", "\"double\"",
		`back\slash`, "!event", "*?[a]", "~root", "a;b|c&d>e<f", "#comment", "-v --output x", "@/etc/passwd",
		"日本語", "a\nb", "\t", "x\x00y",
	}
	for _, v := range values {
		cmd := append([]byte("curl "), appendQuoted(nil, []byte(v))...)
		if bytes.IndexByte([]byte(v), 0) >= 0 {
			// A shell cannot pass NUL in an argument; the split must still
			// be right, which words checks.
			if w := words(t, cmd); len(w) != 2 || string(w[1]) != v {
				t.Errorf("%q: words %q", v, w)
			}
			continue
		}
		got := shellWords(t, cmd)
		if len(got) != 2 || string(got[1]) != v {
			t.Errorf("%q: the shell read %q", v, got)
		}
	}
}

func TestCurlCommand(t *testing.T) {
	head := "POST /api/x?a=1&b='2' HTTP/1.1\r\nHost: shop.example:8080\r\nUser-Agent: sqlmap/1.8\r\n" +
		"Content-Type: application/json\r\nContent-Length: 14\r\nX-Quote: it's $(id) `id`\r\nX-Empty:\r\n\r\n"
	c := CurlCommand(input(head, `{"q":"' OR 1"}`, false))
	if c.Refused != nil {
		t.Fatalf("refused: %+v", c.Refused)
	}
	want := `curl --http1.1 -X 'POST' --globoff --request-target '/api/x?a=1&b='\''2'\''' ` +
		`-H 'User-Agent: sqlmap/1.8' -H 'Content-Type: application/json' ` +
		`-H 'X-Quote: it'\''s $(id) ` + "`id`" + `' -H 'X-Empty;' -H 'Accept:' -H 'Expect:' ` +
		`--data-raw '{"q":"'\'' OR 1"}' --url 'http://shop.example:8080/'`
	if string(c.Command) != want {
		t.Errorf("command\n got %s\nwant %s", c.Command, want)
	}
	if len(c.Notes) != 0 || c.BodyFile != "" {
		t.Errorf("notes %v, body file %q", c.Notes, c.BodyFile)
	}
	got := shellWords(t, c.Command)
	for _, w := range [][2]string{
		{"--request-target", "/api/x?a=1&b='2'"},
		{"--data-raw", `{"q":"' OR 1"}`},
	} {
		i := slices.IndexFunc(got, func(b []byte) bool { return string(b) == w[0] })
		if i < 0 || i+1 >= len(got) || string(got[i+1]) != w[1] {
			t.Errorf("%s: the shell read %q", w[0], got)
		}
	}
	if !slices.ContainsFunc(got, func(b []byte) bool { return string(b) == "X-Quote: it's $(id) `id`" }) {
		t.Errorf("X-Quote: the shell read %q", got)
	}
}

func TestCurlWithoutBodyOrHost(t *testing.T) {
	c := CurlCommand(input("GET / HTTP/1.0\r\n\r\n", "", false))
	want := `curl --http1.0 -X 'GET' --globoff --request-target '/' -H 'Host:' -H 'User-Agent:' -H 'Accept:' --url 'http://host.invalid/'`
	if string(c.Command) != want || !slices.Equal(c.Notes, []string{NoteHostPlaceholder}) {
		t.Errorf("got %s %v", c.Command, c.Notes)
	}
	c = CurlCommand(input("HEAD /x HTTP/1.1\r\nHost: a\r\nAccept: */*\r\nUser-Agent: u\r\n\r\n", "", false))
	if want := `curl --http1.1 --head --globoff --request-target '/x' -H 'Accept: */*' -H 'User-Agent: u' --url 'http://a/'`; string(c.Command) != want {
		t.Errorf("head: %s", c.Command)
	}
}

func TestCurlHostileHost(t *testing.T) {
	for _, host := range []string{"evil.example@shop.example", "a/b", "a b", "a%2fb", "[::1", "x:99999999", "a?b", "a#b", ""} {
		c := CurlCommand(input("GET / HTTP/1.1\r\nHost: "+host+"\r\n\r\n", "", false))
		if c.Refused != nil {
			t.Errorf("%q refused", host)
			continue
		}
		if !bytes.HasSuffix(c.Command, []byte(`--url 'http://host.invalid/'`)) || !slices.Contains(c.Notes, NoteHostPlaceholder) {
			t.Errorf("%q: %s", host, c.Command)
		}
		// The field is sent as it arrived.
		arg := "Host: " + host
		if host == "" {
			arg = "Host;"
		}
		if !slices.ContainsFunc(words(t, c.Command), func(b []byte) bool { return string(b) == arg }) {
			t.Errorf("%q: field missing in %s", host, c.Command)
		}
	}
	for _, host := range []string{"shop.example", "192.0.2.1:80", "[2001:db8::1]:8443", "under_score.example"} {
		c := CurlCommand(input("GET / HTTP/1.1\r\nHost: "+host+"\r\n\r\n", "", false))
		if !bytes.HasSuffix(c.Command, []byte(`--url 'http://`+host+`/'`)) || bytes.Contains(c.Command, []byte("-H 'Host")) {
			t.Errorf("%q: %s", host, c.Command)
		}
	}
}

func TestCurlRefusesUnsafeValues(t *testing.T) {
	values := map[string]string{
		"tab": "a\tb", "escape": "\x1b[31m", "nul": "a\x00b", "del": "a\x7f", "c1": "a\u0085", "invalid": "a\xffb",
		"bidi": "a\u202eb", "isolate": "\u2066x", "zero width": "a\u200bb", "nbsp": "a\u00a0b", "ideographic space": "a\u3000b",
		"line separator": "a\u2028b", "bom": "\ufeffa", "soft hyphen": "a\u00adb", "tag": "a\U000e0041", "variation": "a\ufe0f",
		"hangul filler": "a\u3164", "replacement": "a\ufffdb", "private use": "a\ue000", "noncharacter": "a\ufdd0",
		"cr": "a\rb",
	}
	for name, v := range values {
		c := CurlCommand(input("GET / HTTP/1.1\r\nHost: a\r\nX-Ok: 1\r\nX: "+v+"\r\n\r\n", "", false))
		if c.Command != nil || c.Refused == nil || *c.Refused != (Refusal{Code: RefusedUnsafe, In: "field", Field: 2}) {
			t.Errorf("header %s: %+v %q", name, c.Refused, c.Command)
		}
		c = CurlCommand(input("GET /"+v+" HTTP/1.1\r\nHost: a\r\n\r\n", "", false))
		if c.Command != nil || c.Refused == nil || c.Refused.In != "target" {
			t.Errorf("target %s: %+v %q", name, c.Refused, c.Command)
		}
	}
}

func TestCurlRefusesUnreadableHeads(t *testing.T) {
	for name, tc := range map[string]struct {
		head string
		want Refusal
	}{
		"incomplete":     {"GET / HTTP/1.1\r\nHost: a\r\n", Refusal{RefusedUnreadable, "head", -1}},
		"no colon":       {"GET / HTTP/1.1\r\nHost: a\r\nbroken\r\n\r\n", Refusal{RefusedUnreadable, "field", 1}},
		"no target":      {"GET\r\n\r\n", Refusal{RefusedUnreadable, "head", -1}},
		"method":         {"G\"ET / HTTP/1.1\r\n\r\n", Refusal{RefusedNotToken, "method", -1}},
		"name with @":    {"GET / HTTP/1.1\r\n@/etc/passwd: x\r\n\r\n", Refusal{RefusedNotToken, "field", 0}},
		"name with ws":   {"GET / HTTP/1.1\r\nHost : a\r\n\r\n", Refusal{RefusedNotToken, "field", 0}},
		"empty name":     {"GET / HTTP/1.1\r\n: a\r\n\r\n", Refusal{RefusedNotToken, "field", 0}},
		"invalid method": {"G\xffT / HTTP/1.1\r\n\r\n", Refusal{RefusedNotToken, "method", -1}},
	} {
		c := CurlCommand(input(tc.head, "", false))
		if c.Command != nil || c.Refused == nil || *c.Refused != tc.want {
			t.Errorf("%s: %+v", name, c.Refused)
		}
	}
}

func TestCurlBody(t *testing.T) {
	// A body with a line break, or larger than the limit, is read from the
	// download; one that starts with @ stays data.
	lines := "{\n  \"a\": 1\n}"
	c := CurlCommand(input("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 12\r\n\r\n", lines, false))
	if !bytes.Contains(c.Command, []byte(`--data-binary '@request-7-body.bin'`)) || c.BodyFile != BodyFileStored ||
		!slices.Equal(c.Notes, []string{NoteBodyFile}) {
		t.Errorf("lines: %s %v %q", c.Command, c.Notes, c.BodyFile)
	}
	big := strings.Repeat("a", MaxInlineBody+1)
	c = CurlCommand(input("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 65537\r\n\r\n", big, false))
	if c.BodyFile != BodyFileStored || len(c.Command) > 1024 {
		t.Errorf("big: %d bytes, %q", len(c.Command), c.BodyFile)
	}
	c = CurlCommand(input("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 11\r\n\r\n", "@/etc/passwd", false))
	if !bytes.Contains(c.Command, []byte(`--data-raw '@/etc/passwd'`)) {
		t.Errorf("@: %s", c.Command)
	}
	// Chunked: the decoded data, with the field that makes curl chunk it
	// again; the Content-Length field is curl's to write.
	c = CurlCommand(input("POST / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\nContent-Length: 3\r\n\r\n",
		"3\r\nabc\r\n2\r\nde\r\n0\r\nX-T: 1\r\n\r\n", true))
	if !bytes.Contains(c.Command, []byte(`-H 'Transfer-Encoding: chunked' -H 'User-Agent:'`)) ||
		!bytes.Contains(c.Command, []byte(`--data-raw 'abcde'`)) || bytes.Contains(c.Command, []byte("Content-Length")) {
		t.Errorf("chunked: %s", c.Command)
	}
	if want := []string{NoteBodyDecoded, NoteTrailers, NoteContentLength}; !slices.Equal(c.Notes, want) {
		t.Errorf("chunked notes %v, want %v", c.Notes, want)
	}
	c = CurlCommand(input("POST / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n", "5\r\na\x00b", true))
	if !bytes.Contains(c.Command, []byte(`'@request-7-body-decoded.bin'`)) || c.BodyFile != BodyFileDecoded ||
		!slices.Contains(c.Notes, NoteBodyIncomplete) {
		t.Errorf("chunked file: %s %v", c.Command, c.Notes)
	}
	// An empty body announced by Content-Length or the chunked framing is
	// sent as one, and its option keeps its value.
	c = CurlCommand(input("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 0\r\n\r\n", "", false))
	if !bytes.Contains(c.Command, []byte(`--data-raw ''`)) || len(c.Notes) != 0 {
		t.Errorf("empty: %s %v", c.Command, c.Notes)
	}
	c = CurlCommand(input("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n", "", true))
	if !bytes.Contains(c.Command, []byte(`--data-raw '' --url`)) {
		t.Errorf("empty chunked: %s", c.Command)
	}
}

func TestCurlNotes(t *testing.T) {
	in := input("GET / HTTP/1.2\r\nHost: a\r\nX: folded\r\n  on\r\nContent-Length: 1\r\nContent-Length: 1\r\n\r\n", "a", false)
	in.Request.BodySize, in.Request.TrailingSize, in.Request.ParseError = 9, 4, "framing_mismatch"
	c := CurlCommand(in)
	want := []string{NoteParseError, NoteBodyCut, NoteTrailing, NoteFolded, NoteProto, NoteContentLength}
	if !slices.Equal(c.Notes, want) {
		t.Errorf("notes %v, want %v", c.Notes, want)
	}
	if !bytes.Contains(c.Command, []byte(`-H 'X: folded on'`)) {
		t.Errorf("folded: %s", c.Command)
	}
}

func TestHAR(t *testing.T) {
	head := "POST /a?x=%3Cb%3E&y HTTP/1.1\r\nHost: shop.example\r\nCookie: s=1; t\r\nContent-Type: text/plain\r\nX: <script>\"\r\n\r\n"
	in := input(head, "line 1\nline \"2\"", false)
	var buf bytes.Buffer
	refused, err := WriteHAR(&buf, in)
	if refused != nil || err != nil {
		t.Fatal(refused, err)
	}
	var f harFile
	if err := json.Unmarshal(buf.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Log.Entries) != 1 || f.Log.Version != "1.2" || f.Log.Creator.Name != "Skopos" {
		t.Fatalf("log %+v", f.Log)
	}
	e := f.Log.Entries[0]
	r := e.Request
	if r.Method != http.MethodPost || r.URL != "http://shop.example/a?x=%3Cb%3E&y" || r.HTTPVersion != "HTTP/1.1" || r.RequestTarget != "/a?x=%3Cb%3E&y" ||
		r.HeadersSize != int64(len(head)) || r.BodySize != 15 || r.Comment != "" {
		t.Errorf("request %+v", r)
	}
	if want := []harPair{{"Host", "shop.example"}, {"Cookie", "s=1; t"}, {"Content-Type", "text/plain"}, {"X", "<script>\""}}; !slices.Equal(r.Headers, want) {
		t.Errorf("headers %v", r.Headers)
	}
	if want := []harPair{{"s", "1"}, {"t", ""}}; !slices.Equal(r.Cookies, want) {
		t.Errorf("cookies %v", r.Cookies)
	}
	if want := []harPair{{"x", "%3Cb%3E"}, {"y", ""}}; !slices.Equal(r.QueryString, want) {
		t.Errorf("query %v", r.QueryString)
	}
	if r.PostData == nil || *r.PostData != (harPostData{MimeType: "text/plain", Text: "line 1\nline \"2\""}) {
		t.Errorf("post data %+v", r.PostData)
	}
	if e.StartedDateTime != "2025-12-06T05:46:40.123456Z" || e.PeerAddress != "192.0.2.1:4711" ||
		e.Response.Status != 404 || e.Response.StatusText != "Not Found" || e.Response.HTTPVersion != "HTTP/1.1" {
		t.Errorf("entry %+v", e)
	}
	// Members the format requires are present even when empty.
	for _, member := range []string{`"cache": {}`, `"timings": {`, `"cookies": []`, `"headers": []`, `"redirectURL": ""`} {
		if !bytes.Contains(buf.Bytes(), []byte(member)) {
			t.Errorf("missing %s", member)
		}
	}
}

func TestHARBinaryBody(t *testing.T) {
	for name, body := range map[string]string{"invalid": "a\xff\xfeb", "invalid and nul": "\xff\xfe\x00a", "nul": "a\x00b", "escape": "\x1b[2J"} {
		in := input("PUT /u HTTP/1.1\r\nHost: a\r\nContent-Length: 4\r\n\r\n", body, false)
		refused, notes := CheckHAR(in)
		if refused != nil || !slices.Equal(notes, []string{NoteBodyBase64}) {
			t.Errorf("%s: %+v %v", name, refused, notes)
		}
		var buf bytes.Buffer
		if _, err := WriteHAR(&buf, in); err != nil {
			t.Fatal(err)
		}
		var f harFile
		if err := json.Unmarshal(buf.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		pd := f.Log.Entries[0].Request.PostData
		got, err := base64.StdEncoding.DecodeString(pd.Text)
		if pd.Encoding != "base64" || err != nil || string(got) != body {
			t.Errorf("%s: %+v", name, pd)
		}
	}
}

func TestHARRefusesNonUTF8(t *testing.T) {
	for name, tc := range map[string]struct {
		head string
		want Refusal
	}{
		"field value": {"GET / HTTP/1.1\r\nHost: a\r\nX: \xff\r\n\r\n", Refusal{RefusedNotUTF8, "field", 1}},
		"field name":  {"GET / HTTP/1.1\r\nX\xc0: a\r\n\r\n", Refusal{RefusedNotUTF8, "field", 0}},
		"target":      {"GET /\xe2\x82 HTTP/1.1\r\n\r\n", Refusal{RefusedNotUTF8, "target", -1}},
		"method":      {"G\xff / HTTP/1.1\r\n\r\n", Refusal{RefusedNotUTF8, "method", -1}},
		"proto":       {"GET / HTTP/\xff\r\n\r\n", Refusal{RefusedNotUTF8, "proto", -1}},
		"incomplete":  {"GET / HTTP/1.1\r\n", Refusal{RefusedUnreadable, "head", -1}},
	} {
		var buf bytes.Buffer
		refused, err := WriteHAR(&buf, input(tc.head, "", false))
		if err != nil || refused == nil || *refused != tc.want || buf.Len() != 0 {
			t.Errorf("%s: %+v %v %d bytes", name, refused, err, buf.Len())
		}
	}
	// Control characters are text JSON can carry: the export goes ahead.
	var buf bytes.Buffer
	if refused, err := WriteHAR(&buf, input("GET /\x1b HTTP/1.1\r\nX: \u202e\x00\r\n\r\n", "", false)); refused != nil || err != nil {
		t.Errorf("control characters: %+v %v", refused, err)
	}
}

func TestHARChunkedAndCut(t *testing.T) {
	in := input("POST / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n", "3\r\nabc\r\n", true)
	in.Request.TrailingSize = 3
	refused, notes := CheckHAR(in)
	if want := []string{NoteBodyDecoded, NoteBodyIncomplete, NoteTrailing}; refused != nil || !slices.Equal(notes, want) {
		t.Errorf("%+v %v", refused, notes)
	}
	var buf bytes.Buffer
	if _, err := WriteHAR(&buf, in); err != nil {
		t.Fatal(err)
	}
	var f harFile
	if err := json.Unmarshal(buf.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	r := f.Log.Entries[0].Request
	if r.PostData.Text != "abc" || r.BodySize != -1 || !strings.Contains(r.Comment, "decoded data") {
		t.Errorf("%+v", r)
	}
}

func TestHARURL(t *testing.T) {
	for target, want := range map[string]string{
		"/p?q":                  "http://h/p?q",
		"http://other.example/": "http://other.example/",
		"HTTPS://x/":            "HTTPS://x/",
		"*":                     "http://h/",
		"other.example:443":     "http://h/",
	} {
		if got := harURL("http://", "h", []byte(target)); got != want {
			t.Errorf("%q: %q, want %q", target, got, want)
		}
	}
	if got := harURL("https://", "h:8443", []byte("/p")); got != "https://h:8443/p" {
		t.Errorf("over TLS: %q", got)
	}
}

func TestExportOverTLS(t *testing.T) {
	tests := []struct {
		host       string
		serverName []byte
		noted      bool
	}{
		{"shop.example", []byte("shop.example"), false},
		{"Shop.Example:8443", []byte("shop.EXAMPLE"), false},
		// Clients drop the dot at the end of a name from the server name.
		{"shop.example.", []byte("shop.example"), false},
		{"shop.example.:8443", []byte("shop.example"), false},
		{"shop.example", []byte("other.example"), true},
		{"shop.example", nil, true},
		{"192.0.2.1:8443", nil, false},
		{"[2001:db8::1]:8443", nil, false},
		{"192.0.2.1", []byte("shop.example"), true},
		// No host for the URL: what a client sends is host.invalid.
		{"a b", []byte("shop.example"), true},
	}
	for _, tc := range tests {
		in := input("GET /p HTTP/1.1\r\nHost: "+tc.host+"\r\n\r\n", "", false)
		in.Request.TLS = &store.TLS{Version: 0x0304, CipherSuite: 0x1301, ServerName: tc.serverName}
		c := CurlCommand(in)
		if c.Refused != nil {
			t.Fatalf("%s: refused %+v", tc.host, c.Refused)
		}
		got := shellWords(t, c.Command)
		url := string(got[len(got)-1])
		if !strings.HasPrefix(url, "https://") || slices.ContainsFunc(got, func(b []byte) bool {
			return string(b) == "--insecure" || string(b) == "-k"
		}) {
			t.Errorf("%s: command %s", tc.host, c.Command)
		}
		if slices.Contains(c.Notes, NoteServerName) != tc.noted {
			t.Errorf("%s with %q: notes %v", tc.host, tc.serverName, c.Notes)
		}
		refused, notes := CheckHAR(in)
		if refused != nil || slices.Contains(notes, NoteServerName) != tc.noted {
			t.Errorf("%s with %q: HAR notes %v", tc.host, tc.serverName, notes)
		}
		var b strings.Builder
		if _, err := WriteHAR(&b, in); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), `"url": "https://`) {
			t.Errorf("%s: HAR without https: %.300s", tc.host, b.String())
		}
	}
}

func TestBodyFileName(t *testing.T) {
	if BodyFileName(12, false) != "request-12-body.bin" || BodyFileName(12, true) != "request-12-body-decoded.bin" {
		t.Error(BodyFileName(12, false), BodyFileName(12, true))
	}
	if got := DecompressedFileName(12); got != "request-12-body-decompressed.bin" {
		t.Error(got)
	}
}

func FuzzCurlCommand(f *testing.F) {
	f.Add([]byte("POST /a'b HTTP/1.1\r\nHost: x\r\nX: $(id)\r\nContent-Length: 3\r\n\r\n"), []byte("a'b"), false)
	f.Add([]byte("GET / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"), []byte("3\r\n@ab\r\n0\r\n\r\n"), true)
	f.Add([]byte("GET /\u202e HTTP/1.1\r\n\r\n"), []byte{}, false)
	f.Add([]byte("HEAD * HTTP/9\r\nHost: [::1]:80\r\nA:\r\n folded\r\n\r\n"), []byte("\xff"), false)
	f.Fuzz(func(t *testing.T, head, body []byte, chunked bool) {
		in := input(string(head), string(body), chunked)
		c := CurlCommand(in)
		if (c.Command == nil) == (c.Refused == nil) {
			t.Fatalf("command %q, refusal %+v", c.Command, c.Refused)
		}
		if c.Command == nil {
			return
		}
		if Unsafe(c.Command) {
			t.Fatalf("unsafe command %q", c.Command)
		}
		w := words(t, c.Command)
		if string(w[0]) != "curl" {
			t.Fatalf("starts with %q", w[0])
		}
		// Every value is an argument of its own and comes back whole.
		at := func(option string) []byte {
			i := slices.IndexFunc(w, func(b []byte) bool { return string(b) == option })
			if i < 0 || i+1 >= len(w) {
				t.Fatalf("no %s in %q", option, c.Command)
			}
			return w[i+1]
		}
		if !bytes.Equal(at("--request-target"), in.Head.Target) {
			t.Fatalf("target %q, want %q", at("--request-target"), in.Head.Target)
		}
		if u := at("--url"); !hostName.Match(bytes.TrimSuffix(bytes.TrimPrefix(u, []byte("http://")), []byte("/"))) {
			t.Fatalf("url %q", u)
		}
		payload, _ := in.payload()
		if slices.ContainsFunc(w, func(b []byte) bool { return string(b) == "--data-raw" }) && !bytes.Equal(at("--data-raw"), payload) {
			t.Fatalf("body %q, want %q", at("--data-raw"), payload)
		}
		for i := range in.Head.Fields {
			fl := &in.Head.Fields[i]
			if equalFold(fl.Name, "Host") || equalFold(fl.Name, "Content-Length") {
				continue
			}
			if !slices.ContainsFunc(w, func(b []byte) bool { return bytes.Equal(b, headerArg(fl.Name, fl.Value)) }) {
				t.Fatalf("field %d missing in %q", i, c.Command)
			}
		}
	})
}

func FuzzHAR(f *testing.F) {
	f.Add([]byte("POST /a HTTP/1.1\r\nHost: x\r\nCookie: a=1\r\n\r\n"), []byte("\xff\x00"), false)
	f.Add([]byte("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"), []byte("3\r\nabc\r\n0\r\n\r\n"), true)
	f.Add([]byte("GET /\x1b HTTP/1.0\r\nX: \u2028\r\n\r\n"), []byte("text"), false)
	f.Fuzz(func(t *testing.T, head, body []byte, chunked bool) {
		in := input(string(head), string(body), chunked)
		var buf bytes.Buffer
		refused, err := WriteHAR(&buf, in)
		if err != nil {
			t.Fatal(err)
		}
		if refused != nil {
			if buf.Len() != 0 {
				t.Fatal("wrote a refused request")
			}
			return
		}
		var f harFile
		if err := json.Unmarshal(buf.Bytes(), &f); err != nil {
			t.Fatalf("%v in %s", err, buf.Bytes())
		}
		r := f.Log.Entries[0].Request
		if r.Method != string(in.Head.Method) || r.RequestTarget != string(in.Head.Target) || len(r.Headers) != len(in.Head.Fields) {
			t.Fatalf("request %+v", r)
		}
		for i, h := range r.Headers {
			if h.Name != string(in.Head.Fields[i].Name) || h.Value != string(in.Head.Fields[i].Value) {
				t.Fatalf("field %d: %+v", i, h)
			}
		}
		// The body comes back byte for byte.
		payload, has := in.payload()
		if !has {
			if r.PostData != nil {
				t.Fatal("post data without a body")
			}
			return
		}
		got := []byte(r.PostData.Text)
		if r.PostData.Encoding == "base64" {
			if got, err = base64.StdEncoding.DecodeString(r.PostData.Text); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("body %q, want %q", got, payload)
		}
	})
}

// A trusted proxy's scheme is noted where it differs from the connection;
// the URL keeps the scheme of the connection. The client it reported goes
// into the HAR file next to the peer.
func TestExportBehindTrustedProxy(t *testing.T) {
	tests := []struct {
		name  string
		tls   bool
		proxy *store.Proxy
		noted bool
	}{
		{"no proxy", false, nil, false},
		{"https ended at the proxy", false, &store.Proxy{Header: "x-forwarded-for", Proto: "https"}, true},
		{"same scheme", false, &store.Proxy{Header: "x-forwarded-for", Proto: "http"}, false},
		{"no scheme", true, &store.Proxy{Header: "x-forwarded-for"}, false},
		{"http before TLS to Skopos", true, &store.Proxy{Header: "forwarded", Proto: "http"}, true},
	}
	for _, tc := range tests {
		in := input("GET /p HTTP/1.1\r\nHost: shop.example\r\n\r\n", "", false)
		in.Request.Proxy = tc.proxy
		in.Request.ClientAddr = "203.0.113.9"
		scheme := "http://"
		if tc.tls {
			in.Request.TLS = &store.TLS{Version: 0x0304, CipherSuite: 0x1301, ServerName: []byte("shop.example")}
			scheme = "https://"
		}
		c := CurlCommand(in)
		if slices.Contains(c.Notes, NoteProxyScheme) != tc.noted || !strings.Contains(string(c.Command), "'"+scheme+"shop.example/'") {
			t.Errorf("%s: %s %v", tc.name, c.Command, c.Notes)
		}
		_, notes := CheckHAR(in)
		if slices.Contains(notes, NoteProxyScheme) != tc.noted {
			t.Errorf("%s: HAR notes %v", tc.name, notes)
		}
		var b strings.Builder
		if _, err := WriteHAR(&b, in); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), `"_clientAddress": "203.0.113.9"`) != (tc.proxy != nil) {
			t.Errorf("%s: client address in HAR: %.600s", tc.name, b.String())
		}
	}
}
