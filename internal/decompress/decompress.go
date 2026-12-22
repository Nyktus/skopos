// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package decompress undoes the content codings of a captured body (gzip,
// deflate, br and zstd) for the analysis, the search and the display. The
// stored bytes stay the source; what this package returns is derived from
// them each time it is needed.
//
// Both the field and the body come from a sender who may want to exhaust
// the decoder: the output, the input read, the number of codings and the
// windows are bounded, every decoder runs in the calling goroutine, and a
// panic in one becomes a reason instead of ending the process. The limits
// are counts of bytes, never a clock, so that the result does not depend on
// the load of the server.
package decompress

import (
	"bytes"
	"errors"
	"io"
)

// Limits of one body.
const (
	// MaxOutput is what each coding may yield: as much as the analysis
	// reads of a body.
	MaxOutput = 1 << 20
	// MaxInput is what each coding may read. Data can be made that costs
	// time and yields nothing, so the limit of the output is not enough.
	// Data that does not compress grows by far less than the 64 KiB on
	// top, so an ordinary body yields its MaxOutput bytes before. zstd may
	// then still hold back the rest of a block, so that the input reaches
	// its limit first.
	MaxInput = MaxOutput + 64<<10
	// MaxStages is how many codings are undone.
	MaxStages = 3

	// maxZstdWindow is the limit of RFC 9659 for zstd in HTTP. Brotli needs
	// no limit of its own: without the large window extension, which stays
	// off, a window has at most 16 MiB.
	maxZstdWindow = 8 << 20
)

// Names of the codings.
const (
	Gzip    = "gzip"
	Deflate = "deflate"
	Brotli  = "br"
	Zstd    = "zstd"
)

// Forms of deflate. RFC 9110 means the zlib format by it, but many clients
// send bare DEFLATE data.
const (
	FormZlib = "zlib"
	FormRaw  = "raw"
)

// Reason says why a body was not decompressed, or not to its end.
type Reason string

// Reasons. The web UI holds the words for each.
const (
	// None means that every coding was undone to its end.
	None Reason = ""
	// OutputLimit and InputLimit mean that MaxOutput or MaxInput was
	// reached.
	OutputLimit Reason = "output_limit"
	InputLimit  Reason = "input_limit"
	// BodyCut means that the data ends early because Skopos did not store
	// the whole body.
	BodyCut Reason = "body_cut"
	// Truncated means that the sender ended the data early.
	Truncated Reason = "truncated"
	// Malformed means that the data breaks the format, or that a checksum
	// is wrong.
	Malformed Reason = "malformed"
	// Trailing means that more bytes follow the end of the data.
	Trailing Reason = "trailing_data"
	// UnknownCoding is a coding that Skopos does not undo.
	UnknownCoding Reason = "unknown_coding"
	// TooManyCodings means more than MaxStages; none is undone then.
	TooManyCodings Reason = "too_many_codings"
	// WindowTooLarge is zstd data that asks for a window above the limit.
	WindowTooLarge Reason = "window_too_large"
	// DictionaryNeeded is data that was compressed with a dictionary.
	DictionaryNeeded Reason = "dictionary_needed"
	// Failed means that the decoder itself failed.
	Failed Reason = "failed"
)

// Limited reports a reason that lies with the limits of Skopos, not with
// the data.
func (r Reason) Limited() bool {
	return r == OutputLimit || r == InputLimit || r == BodyCut
}

// Unsupported reports data that may be valid, but that Skopos does not
// decompress.
func (r Reason) Unsupported() bool {
	return r == UnknownCoding || r == TooManyCodings || r == WindowTooLarge || r == DictionaryNeeded
}

// Broken reports data that does not decompress to its end in any decoder.
func (r Reason) Broken() bool {
	return r == Truncated || r == Malformed || r == Trailing || r == Failed
}

// Stage is one coding that was undone, as far as it went.
type Stage struct {
	// Coding is one of the names above, never bytes of the field.
	Coding string
	// Form is FormZlib or FormRaw for deflate.
	Form string
	// In and Out count the bytes read and written. At a limit, In can be
	// up to a read (maxRead) too large.
	In, Out int
}

// Result is a body without its content codings.
type Result struct {
	// Stages are the codings in the order they were undone, the outermost
	// first. The last one may have failed.
	Stages []Stage
	// Data is the output of the first Undone stages, at most MaxOutput
	// bytes. When a stage fails without output, it is the output of the
	// stage before, which still has the coding that failed.
	Data   []byte
	Undone int
	// Reason is None when Data is the whole body without any coding.
	Reason Reason
}

// Largest returns the largest output of any stage.
func (r *Result) Largest() int {
	n := 0
	for _, s := range r.Stages {
		n = max(n, s.Out)
	}
	return n
}

// Ratio is the size of the largest output to the compressed bytes it was
// made from, 0 without output. The largest counts, not the last, so that a
// body that expands and shrinks again still shows what it costs.
func (r *Result) Ratio() float64 {
	if len(r.Stages) == 0 || r.Stages[0].In == 0 {
		return 0
	}
	return float64(r.Largest()) / float64(r.Stages[0].In)
}

// Body undoes the codings that the values of the Content-Encoding fields
// name, in the order of the fields. cut says that body is only the beginning
// of what was sent, because the rest was not stored. It returns nil when
// there is nothing to undo: no body, or no coding but identity.
func Body(fields [][]byte, body []byte, cut bool) *Result {
	codings := codingsOf(fields)
	if len(codings) == 0 || len(body) == 0 {
		return nil
	}
	if len(codings) > MaxStages {
		return &Result{Reason: TooManyCodings}
	}
	r := &Result{}
	if cut {
		r.Reason = BodyCut
	}
	in := body
	for i := len(codings) - 1; i >= 0; i-- {
		d, ok := decoders[codings[i]]
		if !ok {
			r.Reason = UnknownCoding
			return r
		}
		s := run(d, in)
		s.stage.Coding = codings[i]
		r.Stages = append(r.Stages, s.stage)
		// Input that was cut ends early for a known reason, and data that is
		// broken in itself says more than that or than a limit. A limit of
		// the output or the input says more than a body that was not stored
		// whole: it is what ends the output.
		switch {
		case s.reason == None:
		case s.reason == Truncated || s.reason.Limited():
			if r.Reason == None || s.reason != Truncated && r.Reason.Limited() {
				r.Reason = s.reason
			}
		default:
			r.Reason = s.reason
		}
		if len(s.out) == 0 && s.reason != None {
			return r
		}
		r.Data, r.Undone = s.out, len(r.Stages)
		in = s.out
	}
	return r
}

// maxCodingName is longer than the name of every known coding.
const maxCodingName = 16

// codingsOf reads the Content-Encoding fields as one list, in the order the
// codings were applied. Empty elements and identity are left out, as they
// change nothing. A coding that is not known is "". The list ends after
// MaxStages+1 codings, which is too many already.
func codingsOf(fields [][]byte) []string {
	var out []string
	for _, f := range fields {
		for more := true; more; {
			var e []byte
			e, f, more = bytes.Cut(f, []byte(","))
			e = bytes.Trim(e, " \t")
			if len(e) == 0 {
				continue
			}
			name := ""
			if len(e) <= maxCodingName {
				name = lowerASCII(e)
			}
			switch name {
			case "identity":
				continue
			case "x-gzip":
				name = Gzip
			case Gzip, Deflate, Brotli, Zstd:
			default:
				name = ""
			}
			out = append(out, name)
			if len(out) > MaxStages {
				return out
			}
		}
	}
	return out
}

// lowerASCII lowers A to Z only, so that no other spelling, such as a dotted
// capital I for i, becomes a known name.
func lowerASCII(b []byte) string {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return string(out)
}

// maxRead bounds one read of a decoder that reads ahead, so that Stage.In
// stays close to what the output was made from.
const maxRead = 512

// source is the input of one stage. Decoders that read byte by byte take
// exactly what they need from it.
type source struct {
	b   []byte
	pos int
}

func (s *source) Read(p []byte) (int, error) {
	if s.pos == len(s.b) {
		return 0, io.EOF
	}
	n := copy(p[:min(len(p), maxRead)], s.b[s.pos:])
	s.pos += n
	return n, nil
}

func (s *source) ReadByte() (byte, error) {
	if s.pos == len(s.b) {
		return 0, io.EOF
	}
	c := s.b[s.pos]
	s.pos++
	return c, nil
}

func (s *source) rest() []byte {
	return s.b[s.pos:]
}

// errOutputLimit ends a stage at MaxOutput.
var errOutputLimit = errors.New("output limit reached")

// sink collects the output of one stage.
type sink struct {
	b []byte
}

// from reads r to its end. What r returned before an error is kept.
func (s *sink) from(r io.Reader) error {
	for idle := 0; ; {
		if len(s.b) == cap(s.b) {
			// One byte more than the limit tells an output of exactly that
			// size from a longer one.
			grown := make([]byte, len(s.b), min(max(4096, 2*cap(s.b)), MaxOutput+1))
			copy(grown, s.b)
			s.b = grown
		}
		n, err := r.Read(s.b[len(s.b):cap(s.b)])
		s.b = s.b[:len(s.b)+n]
		switch {
		case len(s.b) > MaxOutput:
			s.b = s.b[:MaxOutput]
			return errOutputLimit
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		case n > 0:
			idle = 0
		default:
			if idle++; idle > 100 {
				return io.ErrNoProgress
			}
		}
	}
}

// outcome is a stage with its output.
type outcome struct {
	stage  Stage
	out    []byte
	reason Reason
}

// run undoes one coding within the limits.
func run(d decoder, in []byte) (o outcome) {
	src := &source{b: in[:min(len(in), MaxInput)]}
	var dst sink
	defer func() {
		if recover() != nil {
			o.reason = Failed
		}
		o.out = dst.b
		o.stage.In, o.stage.Out = src.pos, len(dst.b)
	}()
	var err error
	o.stage.Form, err = d(src, &dst)
	o.reason = reasonOf(err)
	if len(in) > MaxInput && (o.reason == None || o.reason == Truncated) {
		o.reason = InputLimit
	}
	return o
}
