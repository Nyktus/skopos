// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"net/http"

	"github.com/Koebes26/skopos/internal/analysis"
	"github.com/Koebes26/skopos/internal/export"
	"github.com/Koebes26/skopos/internal/rawhttp"
)

// maxRanges bounds the ranges of one anomaly; count says how many there are.
const maxRanges = 100

// span is a range [start, end) of offsets into captured bytes.
type span [2]int

func spanOf(start, n int) *span {
	return &span{start, start + n}
}

// detailJSON is a captured request with its head and trailing bytes and the
// structure derived from them. The body is served on its own, because it
// can be large.
type detailJSON struct {
	Request  summaryJSON `json:"request"`
	Head     []byte      `json:"head"`
	Trailing []byte      `json:"trailing"`
	// ALPN holds the application protocols the client offered in its
	// ClientHello, each Base64, in its order; null without TLS or without
	// the extension.
	ALPN [][]byte `json:"alpn"`
	// ClientHello holds the lists the fingerprint was computed from; null
	// when it was not computed.
	ClientHello *clientHelloJSON `json:"client_hello"`
	Parsed      parsedJSON       `json:"parsed"`
	Body        bodyJSON         `json:"body"`
	Anomalies   []anomalyJSON    `json:"anomalies"`
	Findings    []findingJSON    `json:"findings"`
	// FindingsDropped counts the findings beyond the limit of the analysis.
	FindingsDropped int `json:"findings_dropped"`
	// Export says whether the request can be exported as a curl command
	// and as HAR, with the command itself, so that the UI can copy it in
	// the click that asks for it.
	Export exportJSON `json:"export"`
}

type exportJSON struct {
	Curl curlJSON `json:"curl"`
	HAR  harJSON  `json:"har"`
}

// curlJSON is the curl command, or null and the reason. BodyFile names the
// body download the command reads its body from: "body" or "body_decoded".
type curlJSON struct {
	Command  []byte       `json:"command"`
	Refused  *refusalJSON `json:"refused"`
	Notes    []string     `json:"notes"`
	BodyFile *string      `json:"body_file"`
}

type harJSON struct {
	Refused *refusalJSON `json:"refused"`
	Notes   []string     `json:"notes"`
}

// refusalJSON says why an export is not possible. Field is the index of a
// header field in parsed.fields when In is "field".
type refusalJSON struct {
	Code  string `json:"code"`
	In    string `json:"in"`
	Field *int   `json:"field"`
}

// parsedJSON describes the head. Offsets count from the start of the head.
type parsedJSON struct {
	Complete          bool        `json:"complete"`
	End               int         `json:"end"`
	LeadingEmptyLines int         `json:"leading_empty_lines"`
	BareLF            bool        `json:"bare_lf"`
	FieldsDropped     int         `json:"fields_dropped"`
	Method            *span       `json:"method"`
	Target            *span       `json:"target"`
	Proto             *span       `json:"proto"`
	Fields            []fieldJSON `json:"fields"`
	Query             []paramJSON `json:"query"`
	QueryDropped      int         `json:"query_dropped"`
	Cookies           []paramJSON `json:"cookies"`
	CookiesDropped    int         `json:"cookies_dropped"`
}

// fieldJSON is a header or trailer field. Value is null when the value is
// not a piece of the input; Joined then holds a folded value.
type fieldJSON struct {
	Line    span   `json:"line"`
	Name    span   `json:"name"`
	Value   *span  `json:"value"`
	NoColon bool   `json:"no_colon"`
	Folded  bool   `json:"folded"`
	Joined  []byte `json:"joined"`
}

// paramJSON is a query parameter or a cookie. Name and Value are offsets;
// they are null for a cookie of a folded field, whose bytes are then in
// RawName and RawValue. DecodedName and DecodedValue are set when
// percent-decoding changed the bytes of a query parameter.
type paramJSON struct {
	Name         *span  `json:"name"`
	Value        *span  `json:"value"`
	HasValue     bool   `json:"has_value"`
	RawName      []byte `json:"raw_name"`
	RawValue     []byte `json:"raw_value"`
	DecodedName  []byte `json:"decoded_name"`
	DecodedValue []byte `json:"decoded_value"`
	// Valid is false when an escape was invalid and stayed as it was.
	Valid bool `json:"valid"`
}

// Framing of a body, by the rule of net/http: a Transfer-Encoding field
// means chunked and overrides Content-Length.
const (
	framingChunked       = "chunked"
	framingContentLength = "content_length"
	framingNone          = "none"
)

// bodyJSON describes the framing of the stored body. Offsets count from the
// start of the stored body.
type bodyJSON struct {
	Framing string `json:"framing"`
	// The rest is set for a chunked body only.
	Chunks          []chunkJSON `json:"chunks"`
	ChunksDropped   int         `json:"chunks_dropped"`
	DecodedSize     *int        `json:"decoded_size"`
	Decode          *string     `json:"decode"`
	ErrorAt         *int        `json:"error_at"`
	TrailerFields   []fieldJSON `json:"trailer_fields"`
	TrailersDropped int         `json:"trailers_dropped"`
	// Decompressed describes the body without its content codings, after
	// its chunks; null without a Content-Encoding or without a body.
	Decompressed *decompressedJSON `json:"decompressed"`
}

// chunkJSON is one chunk. The declared size is not sent: it can exceed what
// a JSON number keeps exactly, and the size line holds it.
type chunkJSON struct {
	SizeLine  span `json:"size_line"`
	Data      span `json:"data"`
	Extension bool `json:"extension"`
	// Short reports that the body ended inside the chunk.
	Short bool `json:"short"`
}

// Decode states of a chunked body.
const (
	decodeComplete   = "complete"
	decodeIncomplete = "incomplete"
	decodeMalformed  = "malformed"
)

// anomalyJSON is a structural oddity that the parser saw. In says whether
// the ranges point into the head or the body.
type anomalyJSON struct {
	Code   string `json:"code"`
	In     string `json:"in,omitempty"`
	Ranges []span `json:"ranges"`
	Count  int    `json:"count"`
}

// findingJSON is a pattern the analysis recognized. Range counts in the
// part named by In; it is null for a finding without a place. Parent is the
// index of the finding whose decoded bytes this one was found in (In is
// "decoded"). Decoded holds what the bytes decode to, cut to a limit;
// decoded_size says how much there was.
type findingJSON struct {
	Code        string `json:"code"`
	Variant     string `json:"variant,omitempty"`
	In          string `json:"in,omitempty"`
	Range       *span  `json:"range"`
	Parent      *int   `json:"parent"`
	Decoded     []byte `json:"decoded"`
	DecodedSize int    `json:"decoded_size"`
	Truncated   bool   `json:"truncated"`
}

func detailOf(p *parts) detailJSON {
	req, h := p.req, &p.head
	d := detailJSON{
		Request:  summaryOf(req.RequestSummary),
		Head:     nonNil(req.Head),
		Trailing: nonNil(req.Trailing),
		ALPN:     req.ALPN,
		Parsed:   parsedOf(h),

		ClientHello: clientHelloOf(&req),
	}
	d.Body = bodyOf(p)
	d.Anomalies = anomaliesOf(p)
	d.Findings, d.FindingsDropped = findingsOf(p.analyze())
	d.Export = exportOf(export.Input{Request: req, Head: h, Chunked: p.chunked})
	return d
}

func exportOf(in export.Input) exportJSON {
	c := export.CurlCommand(in)
	cj := curlJSON{Command: c.Command, Refused: refusalOf(c.Refused), Notes: nonNilCodes(c.Notes)}
	if c.BodyFile != "" {
		f := c.BodyFile
		cj.BodyFile = &f
	}
	refused, notes := export.CheckHAR(in)
	return exportJSON{Curl: cj, HAR: harJSON{Refused: refusalOf(refused), Notes: nonNilCodes(notes)}}
}

func refusalOf(r *export.Refusal) *refusalJSON {
	if r == nil {
		return nil
	}
	rj := &refusalJSON{Code: r.Code, In: r.In}
	if r.Field >= 0 {
		field := r.Field
		rj.Field = &field
	}
	return rj
}

func findingsOf(res analysis.Result) ([]findingJSON, int) {
	out := make([]findingJSON, 0, len(res.Findings))
	for _, f := range res.Findings {
		out = append(out, findingOf(f))
	}
	return out, res.Dropped
}

func findingOf(f analysis.Finding) findingJSON {
	fj := findingJSON{
		Code: f.Code, Variant: f.Variant, In: string(f.In),
		Decoded: f.Decoded, DecodedSize: f.DecodedSize, Truncated: f.Truncated,
	}
	if f.In != analysis.InNone {
		fj.Range = &span{f.Start, f.End}
	}
	if f.Parent >= 0 {
		parent := f.Parent
		fj.Parent = &parent
	}
	return fj
}

func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

func parsedOf(h *rawhttp.Head) parsedJSON {
	p := parsedJSON{
		Complete: h.Complete(), End: h.End, LeadingEmptyLines: h.Leading, BareLF: h.BareLF,
		FieldsDropped: h.Dropped, Fields: fieldsOf(h.Fields),
		Query: []paramJSON{}, Cookies: []paramJSON{},
	}
	targetStart := h.Line + len(h.Method) + 1
	if h.Method != nil {
		p.Method = spanOf(h.Line, len(h.Method))
	}
	if h.Target != nil {
		p.Target = spanOf(targetStart, len(h.Target))
	}
	if h.Proto != nil {
		p.Proto = spanOf(targetStart+len(h.Target)+1, len(h.Proto))
	}
	query, dropped := rawhttp.Query(h.Target)
	p.QueryDropped = dropped
	for _, q := range query {
		pj := paramJSON{Name: spanOf(targetStart+q.Start, len(q.Name)), HasValue: q.HasValue}
		name, valid := rawhttp.Unescape(q.Name, true)
		if !bytes.Equal(name, q.Name) {
			pj.DecodedName = name
		}
		pj.Valid = valid
		if q.HasValue {
			pj.Value = spanOf(targetStart+q.ValueStart, len(q.Value))
			value, valid := rawhttp.Unescape(q.Value, true)
			if !bytes.Equal(value, q.Value) {
				pj.DecodedValue = value
			}
			pj.Valid = pj.Valid && valid
		}
		p.Query = append(p.Query, pj)
	}
	cookies, dropped := rawhttp.Cookies(h)
	p.CookiesDropped = dropped
	for _, c := range cookies {
		pj := paramJSON{HasValue: c.HasValue, Valid: true}
		if c.Start >= 0 {
			pj.Name = spanOf(c.Start, len(c.Name))
			if c.HasValue {
				pj.Value = spanOf(c.ValueStart, len(c.Value))
			}
		} else {
			pj.RawName = nonNil(c.Name)
			if c.HasValue {
				pj.RawValue = nonNil(c.Value)
			}
		}
		p.Cookies = append(p.Cookies, pj)
	}
	return p
}

func fieldsOf(fields []rawhttp.Field) []fieldJSON {
	out := make([]fieldJSON, 0, len(fields))
	for _, f := range fields {
		fj := fieldJSON{
			Line: span{f.Start, f.End}, Name: span{f.Start, f.Start + len(f.Name)},
			NoColon: f.NoColon, Folded: f.Folded,
		}
		switch {
		case f.ValueStart >= 0:
			fj.Value = spanOf(f.ValueStart, len(f.Value))
		case f.Folded:
			fj.Joined = nonNil(f.Value)
		}
		out = append(out, fj)
	}
	return out
}

func framingOf(h *rawhttp.Head) string {
	if _, ok := h.Get("Transfer-Encoding"); ok && !beforeHTTP11(h) {
		return framingChunked
	}
	if _, ok := h.Get("Content-Length"); ok {
		return framingContentLength
	}
	return framingNone
}

// beforeHTTP11 reports a request line with a protocol before HTTP/1.1, for
// which net/http ignores Transfer-Encoding and frames the body by
// Content-Length. A protocol that does not parse is not judged.
func beforeHTTP11(h *rawhttp.Head) bool {
	major, minor, ok := http.ParseHTTPVersion(string(h.Proto))
	return ok && (major < 1 || major == 1 && minor < 1)
}

func bodyOf(p *parts) bodyJSON {
	b := bodyJSON{Framing: framingOf(&p.head), Decompressed: decompressedOf(p.decompressed)}
	c := p.chunked
	if c == nil {
		return b
	}
	b.Chunks = make([]chunkJSON, 0, len(c.Chunks))
	for _, ch := range c.Chunks {
		b.Chunks = append(b.Chunks, chunkJSON{
			SizeLine: span{ch.Start, ch.Data}, Data: span{ch.Data, ch.End}, Extension: ch.Extension,
			Short: uint64(ch.End-ch.Data) < ch.Size, //nolint:gosec // G115: End is not before Data
		})
	}
	b.ChunksDropped = c.ChunksDropped
	size := len(c.Data)
	b.DecodedSize = &size
	state := decodeIncomplete
	switch {
	case c.Err != nil:
		state = decodeMalformed
		at := c.ErrAt
		b.ErrorAt = &at
	case c.Complete():
		state = decodeComplete
	}
	b.Decode = &state
	b.TrailerFields = fieldsOf(c.Trailers)
	b.TrailersDropped = c.TrailersDropped
	return b
}

// anomalies collects the structural oddities of a request in a fixed order.
type anomalies []anomalyJSON

func (as *anomalies) add(code, in string, ranges []span, count int) {
	if len(ranges) > maxRanges {
		ranges = ranges[:maxRanges]
	}
	if ranges == nil {
		ranges = []span{}
	}
	*as = append(*as, anomalyJSON{Code: code, In: in, Ranges: ranges, Count: count})
}

// addFields adds an anomaly for the header fields that match, if any.
func (as *anomalies) addFields(code string, fields []rawhttp.Field, match func(*rawhttp.Field) bool) {
	var ranges []span
	n := 0
	for i := range fields {
		if match(&fields[i]) {
			n++
			if len(ranges) < maxRanges {
				ranges = append(ranges, span{fields[i].Start, fields[i].End})
			}
		}
	}
	if n > 0 {
		as.add(code, inHead, ranges, n)
	}
}

func named(name string) func(*rawhttp.Field) bool {
	return func(f *rawhttp.Field) bool {
		return !f.NoColon && bytes.EqualFold(f.Name, []byte(name)) && asciiOnly(f.Name)
	}
}

// asciiOnly keeps bytes.EqualFold from matching non-ASCII spellings of a
// name, such as the Kelvin sign for k; net/http matches ASCII only.
func asciiOnly(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

const (
	inHead = "head"
	inBody = "body"
)

func anomaliesOf(p *parts) []anomalyJSON {
	req, h, c := p.req, &p.head, p.chunked
	as := anomalies{}
	head := req.Head
	if req.ParseError != "" {
		as.add("request_rejected", "", nil, 1)
	}
	if !h.Complete() {
		as.add("head_incomplete", "", nil, 1)
	}
	if h.Leading > 0 {
		as.add("leading_empty_lines", inHead, []span{{0, h.Line}}, h.Leading)
	}
	if h.BareLF {
		end := h.End
		if end == 0 {
			end = len(head)
		}
		var ranges []span
		n := 0
		for i := range end {
			if head[i] == '\n' && (i == 0 || head[i-1] != '\r') {
				n++
				if len(ranges) < maxRanges {
					ranges = append(ranges, span{i, i + 1})
				}
			}
		}
		as.add("bare_lf", inHead, ranges, n)
	}
	as.addFields("obs_fold", h.Fields, func(f *rawhttp.Field) bool { return f.Folded })
	as.addFields("field_without_colon", h.Fields, func(f *rawhttp.Field) bool { return f.NoColon })
	as.addFields("space_before_colon", h.Fields, func(f *rawhttp.Field) bool {
		return !f.NoColon && len(f.Name) > 0 && (f.Name[len(f.Name)-1] == ' ' || f.Name[len(f.Name)-1] == '\t')
	})
	if h.Dropped > 0 {
		as.add("fields_dropped", "", nil, h.Dropped)
	}
	for _, d := range []struct{ code, name string }{
		{"duplicate_host", "Host"},
		{"duplicate_content_length", "Content-Length"},
		{"duplicate_transfer_encoding", "Transfer-Encoding"},
	} {
		match := named(d.name)
		n := 0
		for i := range h.Fields {
			if match(&h.Fields[i]) {
				n++
			}
		}
		if n > 1 {
			as.addFields(d.code, h.Fields, match)
		}
	}
	cl, te := named("Content-Length"), named("Transfer-Encoding")
	hasCL, hasTE := false, false
	for i := range h.Fields {
		hasCL = hasCL || cl(&h.Fields[i])
		hasTE = hasTE || te(&h.Fields[i])
	}
	if hasCL && hasTE {
		as.addFields("content_length_with_transfer_encoding", h.Fields, func(f *rawhttp.Field) bool {
			return cl(f) || te(f)
		})
	}
	if hasTE && beforeHTTP11(h) {
		as.addFields("transfer_encoding_ignored", h.Fields, te)
	}
	if c != nil {
		if c.BareLFCount > 0 {
			ranges := make([]span, 0, min(len(c.BareLFs), maxRanges))
			for _, at := range c.BareLFs[:min(len(c.BareLFs), maxRanges)] {
				ranges = append(ranges, span{at, at + 1})
			}
			as.add("bare_lf", inBody, ranges, c.BareLFCount)
		}
		if c.Extensions > 0 {
			var ranges []span
			for _, ch := range c.Chunks {
				if ch.Extension && len(ranges) < maxRanges {
					ranges = append(ranges, span{ch.Start, ch.Data})
				}
			}
			as.add("chunk_extension", inBody, ranges, c.Extensions)
		}
		if n := len(c.Trailers) + c.TrailersDropped; n > 0 {
			var tr []span
			for _, f := range c.Trailers {
				tr = append(tr, span{f.Start, f.End})
			}
			as.add("chunked_trailer_fields", inBody, tr, n)
		}
		if c.Err != nil {
			as.add("chunked_malformed", inBody, []span{{c.ErrAt, min(c.ErrAt+1, len(req.Body))}}, 1)
		}
	}
	if d := p.decompressed; d != nil {
		switch {
		case d.Reason.Unsupported():
			as.addFields("content_encoding_unsupported", h.Fields, isContentEncoding)
		case d.Reason.Broken():
			as.add("content_encoding_malformed", "", nil, 1)
		}
	}
	if bodyCut(req) {
		as.add("body_truncated", "", nil, 1)
	}
	if req.TrailingSize > 0 {
		as.add("trailing_bytes", "", nil, 1)
	}
	return as
}
