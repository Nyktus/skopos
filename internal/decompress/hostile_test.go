// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package decompress

import "bytes"

// bitWriter writes bits from the lowest of each byte on, as DEFLATE and
// Brotli read them.
type bitWriter struct {
	b []byte
	n int
}

func (w *bitWriter) put(v uint64, n int) {
	for i := range n {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		if v>>i&1 == 1 {
			w.b[len(w.b)-1] |= 1 << (w.n % 8)
		}
		w.n++
	}
}

func repeatTo(size int, unit []byte) []byte {
	return bytes.Repeat(unit, size/len(unit))
}

// emptyDynamicBlocks is DEFLATE data of blocks that each define their own
// Huffman codes and hold nothing.
func emptyDynamicBlocks(size int) []byte {
	w := &bitWriter{}
	for len(w.b) < size {
		w.put(0, 1)  // not the last block
		w.put(2, 2)  // dynamic codes
		w.put(0, 5)  // 257 literal and length codes
		w.put(0, 5)  // one distance code
		w.put(14, 4) // 18 code length codes
		for i := range 18 {
			// Only the symbols 18 (a run of zeros) and 1 have a code.
			if i == 2 || i == 17 {
				w.put(1, 3)
			} else {
				w.put(0, 3)
			}
		}
		w.put(1, 1)
		w.put(127, 7) // 138 zeros
		w.put(1, 1)
		w.put(107, 7) // 118 zeros
		w.put(0, 1)   // the end of the block has a code of one bit
		w.put(0, 1)   // and so has the distance
		w.put(0, 1)   // end of the block
	}
	return w.b
}

// brotliContextMaps is Brotli data of meta-blocks that each define 256 types
// of literals with a context map of 16 KiB and hold one byte, the most work
// for a byte of input that was found for any of the codings.
func brotliContextMaps(size int) []byte {
	w := &bitWriter{}
	w.put(0, 1) // window of 64 KiB
	one := func(alphabetBits int, symbol uint64) {
		w.put(1, 2) // simple prefix code
		w.put(0, 2) // of one symbol
		w.put(symbol, alphabetBits)
	}
	for len(w.b) < size {
		w.put(0, 1)  // not the last meta-block
		w.put(0, 2)  // four nibbles of length
		w.put(0, 16) // one byte
		w.put(0, 1)  // compressed
		w.put(1, 1)  // 256 types of literals
		w.put(7, 3)
		w.put(127, 7)
		one(9, 0)
		one(5, 0)
		w.put(0, 2)
		w.put(0, 1) // one type of commands
		w.put(0, 1) // one type of distances
		w.put(0, 6)
		for range 256 {
			w.put(0, 2) // context mode
		}
		w.put(1, 1) // two trees of literals
		w.put(0, 3)
		w.put(1, 1) // run lengths up to 2^16
		w.put(15, 4)
		one(5, 14) // a run of 2^14 zeros
		w.put(0, 14)
		w.put(1, 1) // inverse move to front
		w.put(0, 1) // one tree of distances
		one(8, 'a')
		one(8, 'a')
		one(10, 8) // insert one literal
		one(6, 0)
	}
	return w.b
}
