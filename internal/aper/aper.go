// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package aper is a small encoder and decoder for the ALIGNED variant of the
// Packed Encoding Rules (ITU-T X.691), the transfer syntax of NRPPa (TS
// 38.455 clause 9.1). It offers the primitives; the message types call them
// in ASN.1 order. Clause numbers below are those of X.691 (02/2021).
package aper

import (
	"errors"
	"fmt"
	"math/bits"
)

// Errors returned by the Reader.
var (
	ErrShort      = errors.New("aper: encoding too short")
	ErrRange      = errors.New("aper: value out of range")
	ErrFragmented = errors.New("aper: fragmented length not supported")
)

// Writer builds an encoding bit by bit.
type Writer struct {
	buf  []byte
	used uint // bits used in the last octet, 0 means the last octet is full
	err  error
}

// Err returns the first encoding error.
func (w *Writer) Err() error { return w.err }

// Fail records an error found by the caller, e.g. a value outside the
// range of a type.
func (w *Writer) Fail(err error) { w.fail(err) }

func (w *Writer) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// Bytes returns the encoding, padded with zero bits to whole octets.
func (w *Writer) Bytes() ([]byte, error) { return w.buf, w.err }

// Bit writes one bit.
func (w *Writer) Bit(b bool) {
	var v uint64
	if b {
		v = 1
	}
	w.Bits(v, 1)
}

// Bits writes the n low bits of v, most significant first.
func (w *Writer) Bits(v uint64, n uint) {
	for i := int(n) - 1; i >= 0; i-- {
		if w.used == 0 {
			w.buf = append(w.buf, 0)
		}
		if v>>uint(i)&1 == 1 {
			w.buf[len(w.buf)-1] |= 0x80 >> w.used
		}
		w.used = (w.used + 1) % 8
	}
}

// Align pads with zero bits up to the next octet boundary.
func (w *Writer) Align() { w.used = 0 }

// octets writes whole octets at an octet boundary.
func (w *Writer) octets(b []byte) {
	w.Align()
	w.buf = append(w.buf, b...)
}

// bitsFor is the number of bits needed for values 0..r-1.
func bitsFor(r uint64) uint {
	if r <= 1 {
		return 0
	}
	return uint(bits.Len64(r - 1))
}

// octetsFor is the number of octets needed for v (at least one).
func octetsFor(v uint64) int {
	n := (bits.Len64(v) + 7) / 8
	return max(n, 1)
}

func bigEndian(v uint64, n int) []byte {
	b := make([]byte, n)
	for i := n - 1; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}

// Constrained writes a constrained whole number lb <= v <= ub (10.5.7).
func (w *Writer) Constrained(v, lb, ub int64) {
	if v < lb || v > ub {
		w.fail(fmt.Errorf("%w: %d not in %d..%d", ErrRange, v, lb, ub))
		return
	}
	r := uint64(ub-lb) + 1
	off := uint64(v - lb)
	switch {
	case r == 1:
	case r <= 255:
		w.Bits(off, bitsFor(r))
	case r == 256:
		w.Align()
		w.Bits(off, 8)
	case r <= 65536:
		w.Align()
		w.Bits(off, 16)
	default:
		// 10.5.7.4: octet count as a constrained length, then the octets.
		n := octetsFor(off)
		w.Bits(uint64(n-1), bitsFor(uint64(octetsFor(r-1))))
		w.octets(bigEndian(off, n))
	}
}

// ExtConstrained writes an INTEGER (lb..ub, ...) (12.1): an extension bit,
// then the root value, or an unconstrained number outside the root.
func (w *Writer) ExtConstrained(v, lb, ub int64) {
	if v >= lb && v <= ub {
		w.Bit(false)
		w.Constrained(v, lb, ub)
		return
	}
	w.Bit(true)
	w.Unconstrained(v)
}

// Unconstrained writes an unconstrained whole number (10.8): a length and
// the two's complement octets.
func (w *Writer) Unconstrained(v int64) {
	n := 1
	for n < 8 && (v < -(1<<(8*n-1)) || v >= 1<<(8*n-1)) {
		n++
	}
	w.Length(n, 0, -1)
	w.octets(bigEndian(uint64(v), n))
}

// SemiConstrained writes a semi-constrained whole number v >= lb (10.7).
func (w *Writer) SemiConstrained(v, lb int64) {
	if v < lb {
		w.fail(fmt.Errorf("%w: %d below %d", ErrRange, v, lb))
		return
	}
	off := uint64(v - lb)
	n := octetsFor(off)
	w.Length(n, 0, -1)
	w.octets(bigEndian(off, n))
}

// Length writes a length determinant (11.9). ub < 0 means no upper bound.
func (w *Writer) Length(n, lb, ub int) {
	if n < lb || (ub >= 0 && n > ub) {
		w.fail(fmt.Errorf("%w: length %d not in %d..%d", ErrRange, n, lb, ub))
		return
	}
	if ub >= 0 && ub < 65536 {
		w.Constrained(int64(n), int64(lb), int64(ub))
		return
	}
	w.Align()
	switch {
	case n < 128:
		w.Bits(uint64(n), 8)
	case n < 16384:
		w.Bits(0x8000|uint64(n), 16)
	default:
		w.fail(ErrFragmented)
	}
}

// SmallNumber writes a normally small non-negative whole number (11.6).
func (w *Writer) SmallNumber(n uint64) {
	if n <= 63 {
		w.Bit(false)
		w.Bits(n, 6)
		return
	}
	w.Bit(true)
	w.SemiConstrained(int64(n), 0)
}

// Enumerated writes the index of an enumeration with root values 0..root-1
// (14). Indexes from root on are extension values.
func (w *Writer) Enumerated(index, root int, extensible bool) {
	if extensible {
		if index >= root {
			w.Bit(true)
			w.SmallNumber(uint64(index - root))
			return
		}
		w.Bit(false)
	} else if index >= root {
		w.fail(fmt.Errorf("%w: enumeration index %d", ErrRange, index))
		return
	}
	w.Constrained(int64(index), 0, int64(root-1))
}

// OctetString writes an OCTET STRING (SIZE (lb..ub)) (17). ub < 0 means no
// upper bound.
func (w *Writer) OctetString(b []byte, lb, ub int) {
	n := len(b)
	if lb == ub {
		if n != lb {
			w.fail(fmt.Errorf("%w: octet string of %d octets, want %d", ErrRange, n, lb))
			return
		}
		switch {
		case n == 0:
		case n <= 2:
			for _, o := range b {
				w.Bits(uint64(o), 8)
			}
		default:
			w.octets(b)
		}
		return
	}
	w.Length(n, lb, ub)
	if n > 0 {
		w.octets(b)
	}
}

// FixedBitString writes a BIT STRING (SIZE (n)) whose bits are the n low
// bits of v (16.9 and 16.10).
func (w *Writer) FixedBitString(v uint64, n uint) {
	if n > 16 {
		w.Align()
	}
	w.Bits(v, n)
}

// OpenType writes the complete encoding of a value as an open type (11.2):
// a length, then the octets. An empty encoding is sent as one zero octet.
func (w *Writer) OpenType(encoding []byte) {
	if len(encoding) == 0 {
		encoding = []byte{0}
	}
	w.Length(len(encoding), 0, -1)
	w.octets(encoding)
}

// Encode runs f on a new Writer and returns its octets, for open types.
func Encode(f func(*Writer)) ([]byte, error) {
	var w Writer
	f(&w)
	return w.Bytes()
}

// Reader reads an encoding.
type Reader struct {
	buf []byte
	pos uint // bit position
	err error
}

// NewReader reads b.
func NewReader(b []byte) *Reader { return &Reader{buf: b} }

// Err returns the first decoding error. After an error every read returns
// zero values.
func (r *Reader) Err() error { return r.err }

// Fail records an error found by the caller.
func (r *Reader) Fail(err error) { r.fail(err) }

func (r *Reader) fail(err error) {
	if r.err == nil {
		r.err = err
	}
}

// Remaining is the number of unread bits.
func (r *Reader) Remaining() uint { return uint(len(r.buf))*8 - r.pos }

// Bits reads n bits.
func (r *Reader) Bits(n uint) uint64 {
	if r.err != nil {
		return 0
	}
	if n > 64 || r.Remaining() < n {
		r.fail(ErrShort)
		return 0
	}
	var v uint64
	for range n {
		v = v<<1 | uint64(r.buf[r.pos/8]>>(7-r.pos%8)&1)
		r.pos++
	}
	return v
}

// Bit reads one bit.
func (r *Reader) Bit() bool { return r.Bits(1) == 1 }

// Align skips to the next octet boundary.
func (r *Reader) Align() {
	if r.pos%8 != 0 {
		r.pos += 8 - r.pos%8
	}
}

func (r *Reader) octets(n int) []byte {
	r.Align()
	if r.err != nil {
		return nil
	}
	if n < 0 || r.Remaining() < uint(n)*8 {
		r.fail(ErrShort)
		return nil
	}
	start := r.pos / 8
	r.pos += uint(n) * 8
	return append([]byte(nil), r.buf[start:start+uint(n)]...)
}

func fromBigEndian(b []byte) uint64 {
	var v uint64
	for _, o := range b {
		v = v<<8 | uint64(o)
	}
	return v
}

// Constrained reads a constrained whole number (10.5.7).
func (r *Reader) Constrained(lb, ub int64) int64 {
	rng := uint64(ub-lb) + 1
	var off uint64
	switch {
	case rng == 1:
	case rng <= 255:
		off = r.Bits(bitsFor(rng))
	case rng == 256:
		r.Align()
		off = r.Bits(8)
	case rng <= 65536:
		r.Align()
		off = r.Bits(16)
	default:
		n := int(r.Bits(bitsFor(uint64(octetsFor(rng-1))))) + 1
		off = fromBigEndian(r.octets(n))
	}
	if r.err == nil && off > uint64(ub-lb) {
		r.fail(fmt.Errorf("%w: %d not in %d..%d", ErrRange, int64(off)+lb, lb, ub))
		return 0
	}
	return lb + int64(off)
}

// ExtConstrained reads an INTEGER (lb..ub, ...).
func (r *Reader) ExtConstrained(lb, ub int64) int64 {
	if r.Bit() {
		return r.Unconstrained()
	}
	return r.Constrained(lb, ub)
}

// Unconstrained reads an unconstrained whole number (10.8).
func (r *Reader) Unconstrained() int64 {
	n := r.Length(0, -1)
	if n < 1 || n > 8 {
		r.fail(fmt.Errorf("%w: integer of %d octets", ErrRange, n))
		return 0
	}
	b := r.octets(n)
	if r.err != nil {
		return 0
	}
	v := int64(fromBigEndian(b))
	if shift := 64 - 8*uint(n); shift > 0 {
		v = v << shift >> shift // sign extension
	}
	return v
}

// SemiConstrained reads a semi-constrained whole number (10.7).
func (r *Reader) SemiConstrained(lb int64) int64 {
	n := r.Length(0, -1)
	if n < 1 || n > 8 {
		r.fail(fmt.Errorf("%w: integer of %d octets", ErrRange, n))
		return 0
	}
	return lb + int64(fromBigEndian(r.octets(n)))
}

// Length reads a length determinant (11.9).
func (r *Reader) Length(lb, ub int) int {
	if ub >= 0 && ub < 65536 {
		return int(r.Constrained(int64(lb), int64(ub)))
	}
	r.Align()
	first := r.Bits(8)
	var n int
	switch {
	case first&0x80 == 0:
		n = int(first)
	case first&0xc0 == 0x80:
		n = int(first&0x3f)<<8 | int(r.Bits(8))
	default:
		r.fail(ErrFragmented)
		return 0
	}
	if n < lb || (ub >= 0 && n > ub) {
		r.fail(fmt.Errorf("%w: length %d not in %d..%d", ErrRange, n, lb, ub))
		return 0
	}
	return n
}

// SmallNumber reads a normally small non-negative whole number (11.6).
func (r *Reader) SmallNumber() uint64 {
	if !r.Bit() {
		return r.Bits(6)
	}
	n := r.SemiConstrained(0)
	// An index or bitmap length: no valid PDU comes near this, and a value
	// past it would overflow an int.
	if n < 0 || n > maxSmallNumber {
		r.fail(fmt.Errorf("%w: normally small number %d", ErrRange, n))
		return 0
	}
	return uint64(n)
}

// maxSmallNumber bounds normally small non-negative whole numbers read.
const maxSmallNumber = 1 << 16

// Enumerated reads an enumeration index. Extension values come back as
// root + their extension index.
func (r *Reader) Enumerated(root int, extensible bool) int {
	if extensible && r.Bit() {
		return root + int(r.SmallNumber())
	}
	return int(r.Constrained(0, int64(root-1)))
}

// OctetString reads an OCTET STRING (SIZE (lb..ub)).
func (r *Reader) OctetString(lb, ub int) []byte {
	if lb == ub {
		switch {
		case lb == 0:
			return []byte{}
		case lb <= 2:
			b := make([]byte, lb)
			for i := range b {
				b[i] = byte(r.Bits(8))
			}
			return b
		default:
			return r.octets(lb)
		}
	}
	n := r.Length(lb, ub)
	if n == 0 {
		return []byte{}
	}
	return r.octets(n)
}

// FixedBitString reads a BIT STRING (SIZE (n)), n <= 64.
func (r *Reader) FixedBitString(n uint) uint64 {
	if n > 16 {
		r.Align()
	}
	return r.Bits(n)
}

// OpenType reads the octets of an open type value.
func (r *Reader) OpenType() []byte {
	return r.octets(r.Length(0, -1))
}

// SkipExtensions reads the extension additions of a SEQUENCE whose
// extension bit was set (19.7 to 19.9) and drops them: this receiver knows
// none of them.
func (r *Reader) SkipExtensions(present bool) {
	if !present {
		return
	}
	n := int(r.SmallNumber()) + 1
	if r.err != nil {
		return
	}
	if r.Remaining() < uint(n) {
		r.fail(ErrShort)
		return
	}
	count := 0
	for range n {
		if r.Bit() {
			count++
		}
	}
	for range count {
		if r.OpenType(); r.err != nil {
			return
		}
	}
}
