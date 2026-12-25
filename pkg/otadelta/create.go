// Package otadelta creates the firmware patches of LoRa OTA delta updates.
//
// A patch is a detools sequential patch without compression, byte for byte
// what `detools create_patch --compression none` writes. Its container cuts
// it into independent 4096-byte pages, each stored as a big-endian 16-bit
// length and raw deflate: the page format the station firmware already
// decodes for complete images.
//
// The matching loop is ported from detools 0.53.1 (bsdiff.c):
//
//	Copyright 2003-2005 Colin Percival
//	Copyright (c) 2019, Erik Moqvist
//	All rights reserved
//
//	Redistribution and use in source and binary forms, with or without
//	modification, are permitted providing that the following conditions
//	are met:
//	1. Redistributions of source code must retain the above copyright
//	   notice, this list of conditions and the following disclaimer.
//	2. Redistributions in binary form must reproduce the above copyright
//	   notice, this list of conditions and the following disclaimer in the
//	   documentation and/or other materials provided with the distribution.
//
//	THIS SOFTWARE IS PROVIDED BY THE AUTHOR ``AS IS'' AND ANY EXPRESS OR
//	IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED
//	WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
//	ARE DISCLAIMED. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY
//	DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
//	DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS
//	OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION)
//	HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT,
//	STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING
//	IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE
//	POSSIBILITY OF SUCH DAMAGE.
package otadelta

import (
	"bytes"
	"errors"
)

// MaxImage bounds both images: larger than any application slot in use.
const MaxImage = 8 << 20

// Create returns the uncompressed detools patch that turns from into to.
func Create(from, to []byte) ([]byte, error) {
	if len(from) == 0 || len(to) == 0 {
		return nil, errors.New("empty image")
	}
	if len(from) > MaxImage || len(to) > MaxImage {
		return nil, errors.New("image too large for a delta")
	}
	// Type sequential, compression none; final size; no data format section.
	patch := appendSize([]byte{0}, len(to))
	patch = appendSize(patch, 0)
	c := creator{sa: suffixArray(from), from: from, to: to, patch: patch}
	c.run()
	return c.patch, nil
}

// appendSize writes detools' signed variable-length integer.
func appendSize(b []byte, value int) []byte {
	var sign byte
	if value < 0 {
		sign, value = 0x40, -value
	}
	c := sign | byte(value&0x3f)
	for value >>= 6; value > 0; value >>= 7 {
		b = append(b, c|0x80)
		c = byte(value & 0x7f)
	}
	return append(b, c)
}

type creator struct {
	sa       []int32
	from, to []byte
	patch    []byte

	lastScan, lastPos, lastOffset int
}

func matchLength(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// search returns the length and base position of the longest match of target.
func (c *creator) search(target []byte) (length, pos int) {
	lo, hi := 0, len(c.from)
	for hi-lo >= 2 {
		mid := lo + (hi-lo)/2
		s := c.from[c.sa[mid]:]
		n := min(len(s), len(target))
		if bytes.Compare(s[:n], target[:n]) < 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	x := matchLength(c.from[c.sa[lo]:], target)
	y := matchLength(c.from[c.sa[hi]:], target)
	if x > y {
		return x, int(c.sa[lo])
	}
	return y, int(c.sa[hi])
}

func (c *creator) run() {
	from, to := c.from, c.to
	scan, length, pos := 0, 0, 0
	for scan < len(to) {
		score := 0
		scan += length
		for counted := scan; scan < len(to); scan++ {
			length, pos = c.search(to[scan:])
			for ; counted < scan+length; counted++ {
				if counted+c.lastOffset < len(from) && from[counted+c.lastOffset] == to[counted] {
					score++
				}
			}
			if (length == score && length != 0) || length > score+8 {
				break
			}
			if scan+c.lastOffset < len(from) && from[scan+c.lastOffset] == to[scan] {
				score--
			}
		}
		if length != score || scan == len(to) {
			c.emit(scan, pos)
		}
	}
}

// emit writes one diff, extra and base adjustment triple.
func (c *creator) emit(scan, pos int) {
	from, to := c.from, c.to
	matched, best, diff := 0, 0, 0
	for i := 0; c.lastScan+i < scan && c.lastPos+i < len(from); {
		if from[c.lastPos+i] == to[c.lastScan+i] {
			matched++
		}
		i++
		if matched*2-i > best*2-diff {
			best, diff = matched, i
		}
	}
	back := 0
	if scan < len(to) {
		matched, best = 0, 0
		for i := 1; scan >= c.lastScan+i && pos >= i; i++ {
			if from[pos-i] == to[scan-i] {
				matched++
			}
			if matched*2-i > best*2-back {
				best, back = matched, i
			}
		}
	}
	if overlap := c.lastScan + diff - (scan - back); overlap > 0 {
		score, top, keep := 0, 0, 0
		for i := range overlap {
			if to[c.lastScan+diff-overlap+i] == from[c.lastPos+diff-overlap+i] {
				score++
			}
			if to[scan-back+i] == from[pos-back+i] {
				score--
			}
			if score > top {
				top, keep = score, i+1
			}
		}
		diff += keep - overlap
		back -= keep
	}
	c.patch = appendSize(c.patch, diff)
	for i := range diff {
		c.patch = append(c.patch, to[c.lastScan+i]-from[c.lastPos+i])
	}
	extra := to[c.lastScan+diff : scan-back]
	c.patch = appendSize(c.patch, len(extra))
	c.patch = append(c.patch, extra...)
	c.patch = appendSize(c.patch, pos-back-(c.lastPos+diff))
	c.lastScan, c.lastPos, c.lastOffset = scan-back, pos-back, pos-scan
}
