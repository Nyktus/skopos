// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"math"

	"github.com/Koebes26/skopos/internal/analysis"
	"github.com/Koebes26/skopos/internal/decompress"
	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// maxDecompressions bounds the bodies the API decompresses at a time. One
// can take half a second and some 20 MiB, whatever its size.
const maxDecompressions = 2

// parts is a stored request taken apart: what the detail, the search and the
// analysis derive from its bytes.
type parts struct {
	req  store.Request
	head rawhttp.Head
	// chunked is the body without its chunks, nil when it has none.
	chunked *rawhttp.Chunked
	// decompressed is the body without its content codings, nil when it has
	// none.
	decompressed *decompress.Result
}

// partsOf takes a request apart, all but the decompression.
func partsOf(req store.Request) *parts {
	p := &parts{req: req, head: rawhttp.ParseHead(req.Head)}
	if framingOf(&p.head) == framingChunked {
		c := rawhttp.DecodeChunked(req.Body)
		p.chunked = &c
	}
	return p
}

var isContentEncoding = named("Content-Encoding")

// decompress undoes the content codings of the body, after its chunks.
func (p *parts) decompress() {
	var fields [][]byte
	for i := range p.head.Fields {
		if f := &p.head.Fields[i]; isContentEncoding(f) {
			fields = append(fields, f.Value)
		}
	}
	body, _ := p.body()
	p.decompressed = decompress.Body(fields, body, bodyCut(p.req))
}

// coded reports a request with a body and a Content-Encoding field.
func (p *parts) coded() bool {
	_, ok := p.head.Get("Content-Encoding")
	return ok && len(p.req.Body) > 0
}

// body returns the body without its chunks, if it has any, and the part that
// offsets into it count in.
func (p *parts) body() ([]byte, analysis.Part) {
	if p.chunked != nil {
		return p.chunked.Data, analysis.InBodyDecoded
	}
	return p.req.Body, analysis.InBody
}

func (p *parts) analyze() analysis.Result {
	body, in := p.body()
	var conn *analysis.TLS
	if t := p.req.TLS; t != nil {
		conn = &analysis.TLS{Version: t.Version, CipherSuite: t.CipherSuite}
	}
	return analysis.Analyze(analysis.Input{
		Head: p.req.Head, Parsed: &p.head, Body: body, BodyIn: in, Decompressed: p.decompressed,
		// A request carries a report of the proxy exactly when its peer
		// was a trusted proxy.
		TLS: conn, TrustedPeer: p.req.Proxy != nil,
	})
}

// bodyCut reports that the store holds only the beginning of the body.
func bodyCut(req store.Request) bool {
	return req.BodyStored < req.BodySize || !req.BodySizeExact
}

// decompress undoes the content codings of a body for an answer of the API,
// for at most maxDecompressions requests at a time; the others wait. It
// fails only when ctx ends, which means that nobody waits for the answer.
func (a *api) decompress(ctx context.Context, p *parts) error {
	if !p.coded() {
		return nil
	}
	select {
	case a.decompressions <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-a.decompressions }()
	p.decompress()
	return nil
}

// decompressedJSON describes the body without its content codings. Nothing
// in it is captured data: codings and reasons come from fixed lists.
type decompressedJSON struct {
	// Stages are the codings that were undone, the outermost first; the
	// last one may have failed.
	Stages []stageJSON `json:"stages"`
	// Undone is the number of stages whose output the download holds.
	Undone int `json:"undone"`
	// Size is the size of that output.
	Size int `json:"size"`
	// Ratio is the size of the largest output to the compressed bytes it
	// was made from; null without output.
	Ratio *float64 `json:"ratio"`
	// Reason says why this is not the whole body without any coding; null
	// when it is.
	Reason *string `json:"reason"`
}

type stageJSON struct {
	Coding string `json:"coding"`
	// Form is "zlib" or "raw" for deflate, null for the others.
	Form *string `json:"form"`
	In   int     `json:"in"`
	Out  int     `json:"out"`
}

func decompressedOf(r *decompress.Result) *decompressedJSON {
	if r == nil {
		return nil
	}
	d := &decompressedJSON{
		Stages: make([]stageJSON, 0, len(r.Stages)), Undone: r.Undone, Size: len(r.Data), Reason: nullable(string(r.Reason)),
	}
	for _, s := range r.Stages {
		d.Stages = append(d.Stages, stageJSON{Coding: s.Coding, Form: nullable(s.Form), In: s.In, Out: s.Out})
	}
	// Rounded first, so that a tiny ratio is not shown as 0:1.
	if ratio := math.Round(r.Ratio()*100) / 100; ratio > 0 {
		d.Ratio = &ratio
	}
	return d
}
