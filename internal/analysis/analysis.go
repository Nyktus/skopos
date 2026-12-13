// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package analysis recognizes patterns in a captured request: encodings,
// hashes, tokens, high entropy, scanners and the markers of known attacks.
// It runs when a request is read, like the parsing of its structure, so that
// its offsets always fit the stored bytes and better detectors apply to
// requests captured earlier.
//
// Every detector tolerates any input. Patterns are RE2 (package regexp) and
// run in linear time; the work is bounded by the bytes it is given, which
// Analyze limits. Findings carry a kind and offsets, never markup and never
// a sentence made of captured bytes: the web UI writes the words for a kind.
// Decoded bytes are data for display, with the same rules as captured bytes.
package analysis

import (
	"cmp"
	"slices"

	"github.com/Koebes26/skopos/internal/rawhttp"
)

// Version changes whenever a change of a detector can change the codes it
// reports for a stored request. The codes are stored for the filters of the
// list; a new version makes Skopos analyze stored requests again.
const Version = 1

// Limits of one analysis. They bound the work and the size of the result,
// so that a hostile request cannot make reading it slow or its detail large.
const (
	// MaxBodyBytes of a body are analyzed; a finding says when there was more.
	MaxBodyBytes = 1 << 20
	// MaxFindings are reported; the rest is counted.
	MaxFindings = 200
	// MaxDecodedBytes of decoded bytes are kept per finding.
	MaxDecodedBytes = 4 << 10
	// MaxDecodedTotal of decoded bytes are kept per request.
	MaxDecodedTotal = 64 << 10
	// MaxDepth is how often bytes are decoded: the findings in decoded bytes
	// carry their own decoded bytes, which are not searched again.
	MaxDepth = 2

	// maxCollected bounds the findings held while analyzing, before they
	// are ordered and cut to MaxFindings; beyond it they are only counted.
	maxCollected = 10000
)

// Part names the bytes that the offsets of a finding count in.
type Part string

const (
	// InHead counts from the start of the head.
	InHead Part = "head"
	// InBody counts from the start of the body as stored.
	InBody Part = "body"
	// InBodyDecoded counts from the start of the decoded data of a chunked
	// body.
	InBodyDecoded Part = "body_decoded"
	// InDecoded counts from the start of the decoded bytes of the parent.
	InDecoded Part = "decoded"
	// InNone is a finding that has no place in the bytes.
	InNone Part = ""
)

// Codes of findings. The web UI holds the words for each.
const (
	CodeBase64          = "base64"
	CodePercentEncoding = "percent_encoding"
	CodeHex             = "hex"
	CodeHash            = "hash"
	CodeJWT             = "jwt"
	CodeJWTHeader       = "jwt_header"
	CodeJWTPayload      = "jwt_payload"
	CodeHighEntropy     = "high_entropy"
	CodeScannerAgent    = "scanner_user_agent"
	CodeOASTDomain      = "oast_domain"
	CodePathTraversal   = "path_traversal"
	CodeSQLInjection    = "sql_injection"
	CodeXSS             = "xss"
	CodeTemplate        = "template_injection"
	CodeLog4Shell       = "log4shell"
	CodeCRLF            = "crlf_injection"
	CodeShell           = "shell_injection"
	CodeProbePath       = "probe_path"
	CodePartial         = "analysis_partial"
	CodeFailed          = "analysis_failed"
)

// Finding is one pattern the analysis recognized.
type Finding struct {
	Code string
	// Variant refines the code, such as the algorithm of a hash. It comes
	// from a fixed list in this package, never from the input.
	Variant string
	In      Part
	// Start and End are the offsets [Start, End) in the part.
	Start, End int
	// Parent is the index of the finding whose decoded bytes this one was
	// found in (In is InDecoded), or -1.
	Parent int
	// Decoded holds what the bytes decode to, at most MaxDecodedBytes; nil
	// when nothing was decoded or the budget of the request is spent.
	Decoded []byte
	// DecodedSize is the length of everything decoded.
	DecodedSize int
	// Truncated reports that Decoded holds less than DecodedSize.
	Truncated bool
}

// Result is the outcome of an analysis.
type Result struct {
	// Findings are ordered by part and offset; the findings in the decoded
	// bytes of one follow it.
	Findings []Finding
	// Dropped counts the findings beyond MaxFindings.
	Dropped int
}

// Input is a captured request as the analysis reads it.
type Input struct {
	Head []byte
	// Parsed is the parsed head, if the caller has it already.
	Parsed *rawhttp.Head
	// Body is the body to analyze: the stored bytes, or the decoded data of
	// a chunked body. BodyIn says which.
	Body   []byte
	BodyIn Part
}

// node is a finding while it is collected, with the decoded bytes in full,
// which its children are found in.
type node struct {
	f    Finding
	full []byte
	kids []*node
	// noScan keeps the decoded bytes from being searched: they are a
	// decoded value that was searched already.
	noScan bool
}

// collector gathers the findings of one request within the limits.
type collector struct {
	count   int
	dropped int
}

// add makes a node for a finding, or counts it when too many were collected.
func (c *collector) add(list *[]*node, f Finding, decoded []byte) *node {
	if c.count >= maxCollected {
		c.dropped++
		return nil
	}
	c.count++
	f.Parent = -1
	if decoded != nil {
		f.DecodedSize = len(decoded)
	}
	n := &node{f: f, full: decoded}
	*list = append(*list, n)
	return n
}

// Analyze recognizes patterns in a request. It never panics: a failure of a
// detector becomes the finding analysis_failed, and the request stays
// readable.
func Analyze(in Input) (res Result) {
	defer func() {
		if recover() != nil {
			res = Result{Findings: []Finding{{Code: CodeFailed, In: InNone, Parent: -1}}}
		}
	}()
	h := in.Parsed
	if h == nil {
		parsed := rawhttp.ParseHead(in.Head)
		h = &parsed
	}
	c := &collector{}
	var top []*node
	analyzeHead(c, &top, in.Head, h)
	if len(in.Body) > 0 {
		bodyIn := in.BodyIn
		if bodyIn != InBodyDecoded {
			bodyIn = InBody
		}
		body := in.Body
		if len(body) > MaxBodyBytes {
			c.add(&top, Finding{Code: CodePartial, In: bodyIn, Start: MaxBodyBytes, End: len(body)}, nil)
			body = body[:MaxBodyBytes]
		}
		analyzeBody(c, &top, body, bodyIn, h)
	}
	for _, n := range top {
		if n.full != nil && !n.noScan {
			scan(c, &n.kids, n.full, InDecoded, scopeDecoded, nil)
		}
	}
	return flatten(top, c.dropped)
}

// flatten orders the findings and gives each child the index of its parent,
// within MaxFindings and the budget of decoded bytes.
func flatten(top []*node, dropped int) Result {
	order := func(a, b *node) int {
		return cmp.Or(
			cmp.Compare(partRank(a.f.In), partRank(b.f.In)),
			cmp.Compare(a.f.Start, b.f.Start),
			cmp.Compare(b.f.End, a.f.End),
			cmp.Compare(a.f.Code, b.f.Code),
			cmp.Compare(a.f.Variant, b.f.Variant),
		)
	}
	slices.SortStableFunc(top, order)
	res := Result{Findings: []Finding{}, Dropped: dropped}
	budget := MaxDecodedTotal
	var emit func(n *node, parent int)
	emit = func(n *node, parent int) {
		if len(res.Findings) >= MaxFindings {
			res.Dropped += 1 + count(n.kids)
			return
		}
		f := n.f
		f.Parent = parent
		if n.full != nil {
			keep := min(len(n.full), MaxDecodedBytes, budget)
			if keep > 0 || len(n.full) == 0 {
				f.Decoded = n.full[:keep:keep]
			}
			budget -= keep
			f.Truncated = keep < len(n.full)
		}
		res.Findings = append(res.Findings, f)
		self := len(res.Findings) - 1
		slices.SortStableFunc(n.kids, order)
		for _, k := range n.kids {
			emit(k, self)
		}
	}
	for _, n := range top {
		emit(n, -1)
	}
	return res
}

func count(ns []*node) int {
	n := len(ns)
	for _, k := range ns {
		n += count(k.kids)
	}
	return n
}

func partRank(p Part) int {
	switch p {
	case InHead:
		return 0
	case InBody:
		return 1
	case InBodyDecoded:
		return 2
	case InDecoded:
		return 3
	default:
		return 4
	}
}
