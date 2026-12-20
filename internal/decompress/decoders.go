// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package decompress

import (
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// decoder undoes one coding from src into dst and returns the form it found
// and how it ended.
type decoder func(src *source, dst *sink) (form string, err error)

var decoders = map[string]decoder{
	Gzip:    ungzip,
	Deflate: inflate,
	Brotli:  unbrotli,
	Zstd:    unzstd,
}

// errTrailing means that bytes follow the end of the data.
var errTrailing = errors.New("data after the end")

// reasonOf maps the errors of the decoders. Their texts are not kept.
func reasonOf(err error) Reason {
	switch {
	case err == nil:
		return None
	case errors.Is(err, errOutputLimit):
		return OutputLimit
	case errors.Is(err, errTrailing):
		return Trailing
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return Truncated
	case errors.Is(err, zstd.ErrWindowSizeExceeded):
		return WindowTooLarge
	case errors.Is(err, zstd.ErrUnknownDictionary), errors.Is(err, zlib.ErrDictionary):
		return DictionaryNeeded
	default:
		return Malformed
	}
}

// ungzip reads the members one by one, because the reader of the standard
// library reports bytes after the last member like a broken one.
func ungzip(src *source, dst *sink) (string, error) {
	z, err := gzip.NewReader(src)
	if err != nil {
		return "", err
	}
	for {
		z.Multistream(false)
		if err := dst.from(z); err != nil {
			return "", err
		}
		rest := src.rest()
		if len(rest) == 0 {
			return "", nil
		}
		if rest[0] != 0x1f || len(rest) > 1 && rest[1] != 0x8b {
			return "", errTrailing
		}
		if err := z.Reset(src); err != nil {
			return "", err
		}
	}
}

// inflate reads the zlib format when the data starts with its header, and
// bare DEFLATE data otherwise. No encoder writes bare data that looks like
// the header: it would be a stored block with nonzero padding.
func inflate(src *source, dst *sink) (string, error) {
	form, open := FormRaw, func() (io.Reader, error) { return flate.NewReader(src), nil }
	if b := src.b; len(b) >= 2 && b[0]&0x0f == 8 && b[0]>>4 <= 7 && (int(b[0])<<8|int(b[1]))%31 == 0 {
		form, open = FormZlib, func() (io.Reader, error) { return zlib.NewReader(src) }
	}
	z, err := open()
	if err != nil {
		return form, err
	}
	if err := dst.from(z); err != nil {
		return form, err
	}
	if len(src.rest()) > 0 {
		return form, errTrailing
	}
	return form, nil
}

// brotliExcess is the text of the error for bytes after the end, which the
// module does not export. A test keeps it up to date.
const brotliExcess = "brotli: excessive input"

func unbrotli(src *source, dst *sink) (string, error) {
	err := dst.from(brotli.NewReaderOptions(src, brotli.ReaderOptions{LargeWindow: false}))
	if err != nil && err.Error() == brotliExcess {
		err = errTrailing
	}
	return "", err
}

func unzstd(src *source, dst *sink) (string, error) {
	if len(src.b) == 0 {
		// The decoder takes no frame at all for a valid end.
		return "", io.ErrUnexpectedEOF
	}
	z, err := zstd.NewReader(src,
		// One decoder that starts no goroutines: they would go on after a
		// limit, and a panic in one could not be recovered.
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(maxZstdWindow),
		zstd.WithDecoderMaxMemory(maxZstdWindow),
		// Never decode the whole input at once.
		zstd.WithDecodeBuffersBelow(0),
	)
	if err != nil {
		return "", err
	}
	err = dst.from(z)
	z.Close()
	// Every frame starts with a magic number. Anything else after the first
	// frame, which takes more than the four bytes of one, is not zstd.
	if errors.Is(err, zstd.ErrMagicMismatch) && src.pos > 4 {
		err = errTrailing
	}
	return "", err
}
