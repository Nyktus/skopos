// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/store"
)

// writeOne stores one request with the given trailing bytes and returns
// its ID.
func (e *env) writeOne(head, body, trailing string) int64 {
	e.t.Helper()
	g := e.createGroup(fmt.Sprintf("/w%d", e.reloads.Load()))
	w, err := e.st.StartGroup(e.t.Context(), g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	req := request(w, []byte(head), []byte(body))
	req.Trailing, req.TrailingSize = []byte(trailing), int64(len(trailing))
	ids, err := e.st.WriteBatch(e.t.Context(), store.Batch{Requests: []store.Request{req}})
	if err != nil {
		e.t.Fatal(err)
	}
	return ids[0]
}

func TestRawDownload(t *testing.T) {
	e := newEnv(t)
	// A head that names a file of its own: the download never takes it.
	head := "POST /x HTTP/1.1\r\nContent-Disposition: attachment; filename=\"evil.sh\"\r\nContent-Length: 4\r\n\r\n"
	id := e.writeOne(head, "a\x00\xff\r", "GET /smuggled HTTP/1.1\r\n\r\n")
	resp := e.do(http.MethodGet, fmt.Sprintf("/api/requests/%d/raw", id), "")
	want := head + "a\x00\xff\r" + "GET /smuggled HTTP/1.1\r\n\r\n"
	if resp.Code != http.StatusOK || string(readAll(t, resp)) != want {
		t.Errorf("raw: %d %q", resp.Code, resp.Body)
	}
	h := resp.Header()
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("Accept-Ranges") != "bytes" ||
		h.Get("Content-Disposition") != fmt.Sprintf(`attachment; filename="request-%d-raw.bin"`, id) {
		t.Errorf("raw headers %v", h)
	}
	e.wantError(http.StatusNotFound, "not_found", http.MethodGet, "/api/requests/999/raw", "")
}

func TestHARDownload(t *testing.T) {
	e := newEnv(t)
	head := "POST /x?a=1 HTTP/1.1\r\nHost: shop.example\r\nContent-Disposition: filename=\"evil.sh\"\r\nContent-Length: 3\r\n\r\n"
	id := e.writeOne(head, "\x00\x01\x02", "")
	resp := e.do(http.MethodGet, fmt.Sprintf("/api/requests/%d/har", id), "")
	if resp.Code != http.StatusOK {
		t.Fatalf("har: %d %s", resp.Code, resp.Body)
	}
	h := resp.Header()
	if h.Get("Content-Type") != "application/json" ||
		h.Get("Content-Disposition") != fmt.Sprintf(`attachment; filename="request-%d.har"`, id) {
		t.Errorf("har headers %v", h)
	}
	var f struct {
		Log struct {
			Entries []struct {
				Request struct {
					URL      string `json:"url"`
					PostData struct {
						Text     string `json:"text"`
						Encoding string `json:"encoding"`
					} `json:"postData"`
				} `json:"request"`
			} `json:"entries"`
		} `json:"log"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &f); err != nil || len(f.Log.Entries) != 1 {
		t.Fatalf("%v: %s", err, resp.Body)
	}
	r := f.Log.Entries[0].Request
	if r.URL != "http://shop.example/x?a=1" || r.PostData.Text != "AAEC" || r.PostData.Encoding != "base64" {
		t.Errorf("%+v", r)
	}

	// A header value that is not UTF-8 has no HAR; the detail says so.
	id = e.writeOne("GET / HTTP/1.1\r\nX: \xff\r\n\r\n", "", "")
	msg := e.wantError(http.StatusConflict, "not_exportable", http.MethodGet, fmt.Sprintf("/api/requests/%d/har", id), "")
	if strings.Contains(msg, "\xff") {
		t.Errorf("message repeats input: %q", msg)
	}
	d, _ := e.detail(id)
	if r := d.Export.HAR.Refused; r == nil || r.Code != "not_utf8" || r.In != "field" || r.Field == nil || *r.Field != 0 {
		t.Errorf("detail: %+v", d.Export.HAR)
	}
	e.wantError(http.StatusNotFound, "not_found", http.MethodGet, "/api/requests/999/har", "")
}

func TestDetailExport(t *testing.T) {
	e := newEnv(t)
	id := e.writeOne("POST /a'b HTTP/1.1\r\nHost: h\r\nUser-Agent: u\r\nAccept: */*\r\nContent-Type: text/plain\r\nContent-Length: 2\r\n\r\n", "hi", "")
	d, raw := e.detail(id)
	c := d.Export.Curl
	want := `curl --http1.1 -X 'POST' --globoff --request-target '/a'\''b' -H 'User-Agent: u' -H 'Accept: */*' ` +
		`-H 'Content-Type: text/plain' -H 'Expect:' --data-raw 'hi' --url 'http://h/'`
	if string(c.Command) != want || c.Refused != nil || c.BodyFile != nil || c.Notes == nil || len(c.Notes) != 0 {
		t.Errorf("curl %+v", c)
	}
	// The command travels as Base64, like every captured value.
	if strings.Contains(raw, "curl --http1.1") {
		t.Errorf("command as text: %s", raw)
	}
	if d.Export.HAR.Refused != nil || d.Export.HAR.Notes == nil {
		t.Errorf("har %+v", d.Export.HAR)
	}

	// A body with a line break is read from the download, by its name.
	id = e.writeOne("POST / HTTP/1.1\r\nHost: h\r\nTransfer-Encoding: chunked\r\n\r\n", "3\r\na\nb\r\n0\r\n\r\n", "")
	d, _ = e.detail(id)
	c = d.Export.Curl
	if c.BodyFile == nil || *c.BodyFile != "body_decoded" ||
		!bytes.Contains(c.Command, fmt.Appendf(nil, "'@request-%d-body-decoded.bin'", id)) ||
		!slices.Equal(c.Notes, []string{"body_decoded", "body_file"}) {
		t.Errorf("body file: %+v", c)
	}
	// The file the command names is the one the download gives.
	resp := e.do(http.MethodGet, fmt.Sprintf("/api/requests/%d/body/decoded", id), "")
	if resp.Header().Get("Content-Disposition") != fmt.Sprintf(`attachment; filename="request-%d-body-decoded.bin"`, id) {
		t.Errorf("download name %v", resp.Header())
	}

	// A value with an escape sequence gets no command.
	id = e.writeOne("GET / HTTP/1.1\r\nHost: h\r\nX: \x1b]52;c;cm0gLXJmIH4=\x07\r\n\r\n", "", "")
	d, _ = e.detail(id)
	c = d.Export.Curl
	if c.Command != nil || c.Refused == nil || c.Refused.Code != "unsafe" || c.Refused.In != "field" || *c.Refused.Field != 1 {
		t.Errorf("unsafe: %+v", c)
	}
	if d.Export.HAR.Refused != nil {
		t.Errorf("har refused: %+v", d.Export.HAR.Refused)
	}
}
