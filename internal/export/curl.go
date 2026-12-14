// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package export

import (
	"bytes"
	"strconv"
)

// MaxInlineBody is the largest body that a curl command carries itself; a
// larger one is read from the downloaded file.
const MaxInlineBody = 64 << 10

// Curl is a curl command for a captured request, or the reason there is
// none.
type Curl struct {
	// Command is one line for a POSIX shell; nil when Refused is set.
	Command []byte
	Refused *Refusal
	Notes   []string
	// BodyFile names the download the command reads its body from:
	// BodyFileStored or BodyFileDecoded; empty when the command carries
	// the body itself or there is none.
	BodyFile string
}

// Parts of a request that a curl command reads its body from.
const (
	BodyFileStored  = "body"
	BodyFileDecoded = "body_decoded"
)

// curlDefaults are the fields curl adds on its own. When the request had
// none of them, the command removes them, so that curl sends what arrived.
// Content-Type and Expect matter only with a body.
var curlDefaults = []struct {
	name     string
	withBody bool
}{
	{"User-Agent", false},
	{"Accept", false},
	{"Content-Type", true},
	{"Expect", true},
}

// CurlCommand writes a command that sends the request again with curl. The
// request line, the header fields in their order and the body go into it
// as HTTP means them: curl writes its own line endings and white space,
// works out Content-Length itself and encodes a chunked body anew. The
// target is sent exactly with --request-target, so that dot segments,
// escapes and forms other than a path survive.
func CurlCommand(in Input) Curl {
	h := in.Head
	if r := checkHead(h); r != nil {
		return Curl{Refused: r}
	}
	if !isToken(h.Method) {
		return Curl{Refused: &Refusal{Code: RefusedNotToken, In: "method", Field: -1}}
	}
	if Unsafe(h.Target) {
		return Curl{Refused: &Refusal{Code: RefusedUnsafe, In: "target", Field: -1}}
	}
	for i := range h.Fields {
		f := &h.Fields[i]
		if !isToken(f.Name) {
			return Curl{Refused: &Refusal{Code: RefusedNotToken, In: "field", Field: i}}
		}
		if Unsafe(f.Value) {
			return Curl{Refused: &Refusal{Code: RefusedUnsafe, In: "field", Field: i}}
		}
	}

	var c Curl
	notes := in.bodyNotes()
	body, hasBody := in.payload()
	cmd := []byte("curl")
	flag := func(option string) {
		cmd = append(cmd, ' ')
		cmd = append(cmd, option...)
	}
	// arg always writes a value, also an empty or nil one.
	arg := func(option string, value []byte) {
		flag(option)
		cmd = append(cmd, ' ')
		cmd = appendQuoted(cmd, value)
	}

	switch string(h.Proto) {
	case "HTTP/1.0":
		flag("--http1.0")
	case "HTTP/1.1":
		flag("--http1.1")
	default:
		flag("--http1.1")
		notes = append(notes, NoteProto)
	}
	// -X HEAD makes curl wait for a body that never comes; --head does
	// not, but curl refuses it together with data.
	if string(h.Method) == "HEAD" && !hasBody {
		flag("--head")
	} else {
		arg("-X", h.Method)
	}
	flag("--globoff")
	arg("--request-target", h.Target)

	host, hostOK := urlHost(h)
	if !hostOK {
		notes = append(notes, NoteHostPlaceholder)
	}
	if in.serverNameDiffers(host) {
		notes = append(notes, NoteServerName)
	}
	if in.proxySchemeDiffers() {
		notes = append(notes, NoteProxyScheme)
	}
	hostSkipped, lengths := false, 0
	for i := range h.Fields {
		f := &h.Fields[i]
		switch {
		case hostOK && !hostSkipped && equalFold(f.Name, "Host"):
			// The URL carries it, and curl sends it from there.
			hostSkipped = true
			continue
		case equalFold(f.Name, "Content-Length"):
			lengths++
			if lengths > 1 || in.Chunked != nil || string(f.Value) != strconv.Itoa(len(body)) {
				notes = append(notes, NoteContentLength)
			}
			continue
		}
		arg("-H", headerArg(f.Name, f.Value))
	}
	if _, ok := h.Get("Host"); !ok {
		arg("-H", []byte("Host:"))
	}
	for _, d := range curlDefaults {
		if _, ok := h.Get(d.name); !ok && (hasBody || !d.withBody) {
			arg("-H", []byte(d.name+":"))
		}
	}

	if hasBody {
		if len(body) <= MaxInlineBody && !Unsafe(body) {
			// --data-raw, because --data-binary reads a file when the data
			// starts with @.
			arg("--data-raw", body)
		} else {
			c.BodyFile = BodyFileStored
			if in.Chunked != nil {
				c.BodyFile = BodyFileDecoded
			}
			arg("--data-binary", []byte("@"+BodyFileName(in.Request.ID, in.Chunked != nil)))
			notes = append(notes, NoteBodyFile)
		}
	}
	// Over TLS, curl checks the certificate of the system it sends to,
	// as it should; --insecure is the analyst's choice to make.
	arg("--url", []byte(in.scheme()+host+"/"))
	c.Command = cmd
	c.Notes = unique(notes)
	return c
}

// headerArg is the argument of -H for a field. An empty value needs the
// form "Name;", because "Name:" makes curl remove the field.
func headerArg(name, value []byte) []byte {
	out := append([]byte{}, name...)
	if len(value) == 0 {
		return append(out, ';')
	}
	out = append(out, ": "...)
	return append(out, value...)
}

// appendQuoted quotes b for a POSIX shell: between single quotes nothing is
// special, and a single quote itself ends the quotes, is escaped, and opens
// them again.
func appendQuoted(dst, b []byte) []byte {
	dst = append(dst, '\'')
	for {
		i := bytes.IndexByte(b, '\'')
		if i < 0 {
			break
		}
		dst = append(dst, b[:i]...)
		dst = append(dst, `'\''`...)
		b = b[i+1:]
	}
	dst = append(dst, b...)
	return append(dst, '\'')
}

// equalFold compares an HTTP name without regard to ASCII case.
func equalFold(b []byte, s string) bool {
	if len(b) != len(s) {
		return false
	}
	for i := range b {
		if lower(b[i]) != lower(s[i]) {
			return false
		}
	}
	return true
}

func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
