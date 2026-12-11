// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package rawhttp

import "errors"

// Limits of the chunked framing. A size line longer than maxChunkLine is an
// error, like in net/http; a hex size with more than 16 digits does not fit
// 64 bits.
const (
	maxChunkLine   = 4096
	maxChunkDigits = 16
)

// ErrChunked means that the bytes do not follow the chunked transfer coding.
var ErrChunked = errors.New("malformed chunked encoding")

type chunkState uint8

const (
	stSize    chunkState = iota // reading a chunk-size line
	stData                      // inside chunk data
	stDataEnd                   // reading the line ending after chunk data
	stTrailer                   // reading trailer lines after the last chunk
	stDone
	stError
)

// ChunkScanner finds the end of a body in the chunked transfer coding. It is
// fed the bytes after the head in pieces of any size and keeps no more than
// the current line, so that the end of a body is found however large the
// body is. It is more tolerant than net/http: lines may end with LF alone,
// which it records, so that it finds the end of every body that net/http
// accepts.
type ChunkScanner struct {
	state   chunkState
	remain  uint64 // bytes of chunk data still to come
	line    []byte // the current size line, without its line ending
	lineLen int    // length of the current trailer or data-end line
	trailer bool   // the current trailer line is not empty

	// Total is the number of bytes consumed so far.
	Total int64
	// BareLF reports a line that ended with LF alone.
	BareLF bool
	// Extensions reports a chunk extension (";name=value").
	Extensions bool
	// Trailers reports at least one trailer field.
	Trailers bool
}

// Done reports whether the body is complete.
func (s *ChunkScanner) Done() bool {
	return s.state == stDone
}

// Err returns ErrChunked once the bytes broke the framing; nil otherwise.
func (s *ChunkScanner) Err() error {
	if s.state == stError {
		return ErrChunked
	}
	return nil
}

// Write consumes the next bytes of the body. It returns how many bytes of p
// belong to the body and whether the body ends within p. If it does, the
// rest of p, p[n:], follows the body. On a framing error it stops at the
// byte that broke the framing and Err reports it; after the end or an
// error, it consumes nothing.
func (s *ChunkScanner) Write(p []byte) (n int, done bool) {
	defer func() { s.Total += int64(n) }()
	for n < len(p) {
		switch s.state {
		case stDone, stError:
			return n, s.state == stDone
		case stData:
			k := len(p) - n
			if s.remain < uint64(k) { //nolint:gosec // G115: k is not negative
				k = int(s.remain) //nolint:gosec // G115: remain is below k here
			}
			n += k
			s.remain -= uint64(k)
			if s.remain == 0 {
				s.state, s.lineLen = stDataEnd, 0
			}
		default:
			c := p[n]
			n++
			s.byte(c)
		}
	}
	return n, s.state == stDone
}

// byte advances the line-based states by one byte.
func (s *ChunkScanner) byte(c byte) {
	switch s.state {
	case stSize:
		if c == '\n' {
			s.endSizeLine()
			return
		}
		if len(s.line) >= maxChunkLine {
			s.state = stError
			return
		}
		s.line = append(s.line, c)
	case stDataEnd:
		// Only CRLF or LF may follow chunk data.
		switch {
		case c == '\r' && s.lineLen == 0:
			s.lineLen++
		case c == '\n':
			if s.lineLen == 0 {
				s.BareLF = true
			}
			s.state = stSize
		default:
			s.state = stError
		}
	case stTrailer:
		switch {
		case c == '\n':
			if !s.trailer {
				s.state = stDone
				return
			}
			s.Trailers = true
			s.trailer, s.lineLen = false, 0
		case c == '\r' && !s.trailer && s.lineLen == 0:
			// Possibly the CR of the empty line that ends the trailer.
			s.lineLen++
		default:
			s.trailer = true
			s.lineLen++
			if s.lineLen > maxChunkLine {
				s.state = stError
			}
		}
	default:
		// Chunk data is consumed in Write; nothing follows the end or an
		// error.
	}
}

func (s *ChunkScanner) endSizeLine() {
	line := s.line
	s.line = s.line[:0]
	if n := len(line); n > 0 && line[n-1] == '\r' {
		line = line[:n-1]
	} else {
		s.BareLF = true
	}
	for i, c := range line {
		if c == ';' {
			s.Extensions = true
			line = line[:i]
			break
		}
	}
	line = trimOWS(line)
	size, ok := parseHex(line)
	if !ok {
		s.state = stError
		return
	}
	if size == 0 {
		s.state, s.trailer, s.lineLen = stTrailer, false, 0
		return
	}
	s.state, s.remain = stData, size
}

func parseHex(b []byte) (uint64, bool) {
	if len(b) == 0 || len(b) > maxChunkDigits {
		return 0, false
	}
	var n uint64
	for _, c := range b {
		var d byte
		switch {
		case '0' <= c && c <= '9':
			d = c - '0'
		case 'a' <= c && c <= 'f':
			d = c - 'a' + 10
		case 'A' <= c && c <= 'F':
			d = c - 'A' + 10
		default:
			return 0, false
		}
		n = n<<4 | uint64(d)
	}
	return n, true
}
