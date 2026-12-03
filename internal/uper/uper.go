// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package uper is the subset of the ASN.1 unaligned packed encoding rules
// (ITU-T X.691, UNALIGNED variant) that LPP (TS 37.355) needs. Unlike the
// aligned variant no field is padded to an octet: every constrained value
// takes the minimum number of bits, and only the complete encoding and each
// open type end on an octet.
package uper

import (
	"errors"
	"fmt"
	"math/bits"
)

var (
	// ErrShort means the encoding ended inside a value.
	ErrShort = errors.New("uper: encoding too short")
	// ErrRange means a value is outside its constraint.
	ErrRange = errors.New("uper: value out of range")
	// ErrFragmented means a length of 16K or more, which LPP never needs.
	ErrFragmented = errors.New("uper: fragmented length not supported")
)

// bitsFor is the number of bits of a constrained whole number of range r
// (X.691 10.5.6): ceil(log2 r), 0 for a single value.
func bitsFor(r uint64) uint {
	if r <= 1 {
		return 0
	}
	return uint(bits.Len64(r - 1))
}

// Writer builds an encoding. The first error sticks and is returned by Bytes.
type Writer struct {
	buf  []byte
	nbit uint
	err  error
}

// Err returns the first error.
func (w *Writer) Err() error { return w.err }

// Fail records an error.
func (w *Writer) Fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// Len is the number of bits written.
func (w *Writer) Len() uint { return w.nbit }

// Bits writes the n low bits of v, most significant first.
func (w *Writer) Bits(v uint64, n uint) {
	for i := n; i > 0; i-- {
		if w.nbit%8 == 0 {
			w.buf = append(w.buf, 0)
		}
		if v>>(i-1)&1 == 1 {
			w.buf[len(w.buf)-1] |= 0x80 >> (w.nbit % 8)
		}
		w.nbit++
	}
}

// Bit writes one bit.
func (w *Writer) Bit(b bool) {
	v := uint64(0)
	if b {
		v = 1
	}
	w.Bits(v, 1)
}

// Constrained writes a constrained whole number lb..ub (10.5.7.1).
func (w *Writer) Constrained(v, lb, ub int64) {
	if v < lb || v > ub {
		w.Fail(fmt.Errorf("%w: %d not in %d..%d", ErrRange, v, lb, ub))
		return
	}
	w.Bits(uint64(v-lb), bitsFor(uint64(ub-lb)+1))
}

// SmallNumber writes a normally small non-negative whole number (10.6).
func (w *Writer) SmallNumber(n uint64) {
	if n <= 63 {
		w.Bits(n, 7)
		return
	}
	w.Bit(true)
	w.semiConstrained(n)
}

// semiConstrained writes a non-negative semi-constrained whole number
// with lower bound 0 (10.7): length octet then the minimal octets.
func (w *Writer) semiConstrained(n uint64) {
	octets := max(1, (bits.Len64(n)+7)/8)
	w.Length(octets)
	w.Bits(n, uint(octets*8))
}

// Length writes an unconstrained length determinant (10.9.3.6, 10.9.3.7).
func (w *Writer) Length(n int) {
	switch {
	case n < 0:
		w.Fail(fmt.Errorf("%w: length %d", ErrRange, n))
	case n < 128:
		w.Bits(uint64(n), 8)
	case n < 16384:
		w.Bits(0x8000|uint64(n), 16)
	default:
		w.Fail(ErrFragmented)
	}
}

// ConstrainedLength writes the length of a SIZE (lb..ub) type, ub < 64K
// (10.9.3.3).
func (w *Writer) ConstrainedLength(n, lb, ub int) {
	if lb == ub {
		if n != lb {
			w.Fail(fmt.Errorf("%w: size %d, not %d", ErrRange, n, lb))
		}
		return
	}
	w.Constrained(int64(n), int64(lb), int64(ub))
}

// Enumerated writes an enumeration index. index >= root is an extension
// value, root + its index among the extensions.
func (w *Writer) Enumerated(index, root int, extensible bool) {
	if extensible {
		w.Bit(index >= root)
		if index >= root {
			w.SmallNumber(uint64(index - root))
			return
		}
	}
	w.Constrained(int64(index), 0, int64(root-1))
}

// Choice writes the index of a CHOICE alternative within the root; an
// extensible CHOICE takes its extension bit first (23.1 to 23.6).
func (w *Writer) Choice(index, root int, extensible bool) {
	if extensible {
		w.Bit(false)
	}
	w.Constrained(int64(index), 0, int64(root-1))
}

// BitString writes a BIT STRING (SIZE (lb..ub)) of n bits taken from the
// most significant end of v (16.8 to 16.11).
func (w *Writer) BitString(v uint64, n uint, lb, ub int) {
	w.ConstrainedLength(int(n), lb, ub)
	w.Bits(v, n)
}

// OpenType writes the complete encoding of a value as an open type (10.2).
func (w *Writer) OpenType(encoding []byte) {
	w.Length(len(encoding))
	for _, b := range encoding {
		w.Bits(uint64(b), 8)
	}
}

// Extensions writes the extension additions of a SEQUENCE whose extension
// bit was set (19.7 to 19.9): groups has one entry per extension addition
// of the type, the complete encoding of the addition or nil when absent.
// The bit-map covers every addition of the type (19.8).
func (w *Writer) Extensions(groups [][]byte) {
	present := false
	for _, g := range groups {
		present = present || g != nil
	}
	if !present {
		w.Fail(errors.New("uper: extension bit set without additions"))
		return
	}
	w.SmallNumber(uint64(len(groups) - 1))
	for _, g := range groups {
		w.Bit(g != nil)
	}
	for _, g := range groups {
		if g != nil {
			w.OpenType(g)
		}
	}
}

// Bytes returns the complete encoding (11.1): padded to an octet, and one
// zero octet when no bit was written.
func (w *Writer) Bytes() ([]byte, error) {
	if w.err != nil {
		return nil, w.err
	}
	if len(w.buf) == 0 {
		return []byte{0}, nil
	}
	return w.buf, nil
}

// Encode runs f on a new Writer and returns the complete encoding.
func Encode(f func(*Writer)) ([]byte, error) {
	w := &Writer{}
	f(w)
	return w.Bytes()
}

// Reader reads an encoding. After the first error every read returns zero
// and Err reports it.
type Reader struct {
	buf []byte
	pos uint
	err error
}

// NewReader reads b.
func NewReader(b []byte) *Reader { return &Reader{buf: b} }

// Err returns the first error.
func (r *Reader) Err() error { return r.err }

// Fail records an error.
func (r *Reader) Fail(err error) {
	if r.err == nil {
		r.err = err
	}
}

// Remaining is the number of unread bits.
func (r *Reader) Remaining() uint { return uint(len(r.buf))*8 - r.pos }

// Bits reads n bits, n <= 64.
func (r *Reader) Bits(n uint) uint64 {
	if r.err != nil {
		return 0
	}
	if n > 64 || r.Remaining() < n {
		r.Fail(ErrShort)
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

// Constrained reads a constrained whole number lb..ub.
func (r *Reader) Constrained(lb, ub int64) int64 {
	off := r.Bits(bitsFor(uint64(ub-lb) + 1))
	if r.err == nil && off > uint64(ub-lb) {
		r.Fail(fmt.Errorf("%w: %d not in %d..%d", ErrRange, int64(off)+lb, lb, ub))
		return 0
	}
	return lb + int64(off)
}

// SmallNumber reads a normally small non-negative whole number.
func (r *Reader) SmallNumber() uint64 {
	if !r.Bit() {
		return r.Bits(6)
	}
	n := r.Length()
	if n < 1 || n > 8 {
		r.Fail(fmt.Errorf("%w: number of %d octets", ErrRange, n))
		return 0
	}
	v := r.Bits(uint(n) * 8)
	// An index or bitmap length: no valid PDU comes near this, and a value
	// past it would overflow an int.
	if v > maxSmallNumber {
		r.Fail(fmt.Errorf("%w: normally small number %d", ErrRange, v))
		return 0
	}
	return v
}

// maxSmallNumber bounds normally small non-negative whole numbers read.
const maxSmallNumber = 1 << 16

// Length reads an unconstrained length determinant.
func (r *Reader) Length() int {
	first := r.Bits(8)
	switch {
	case first&0x80 == 0:
		return int(first)
	case first&0xc0 == 0x80:
		return int(first&0x3f)<<8 | int(r.Bits(8))
	}
	r.Fail(ErrFragmented)
	return 0
}

// ConstrainedLength reads the length of a SIZE (lb..ub) type.
func (r *Reader) ConstrainedLength(lb, ub int) int {
	if lb == ub {
		return lb
	}
	return int(r.Constrained(int64(lb), int64(ub)))
}

// Enumerated reads an enumeration index; extension values come back as
// root + their extension index.
func (r *Reader) Enumerated(root int, extensible bool) int {
	if extensible && r.Bit() {
		return root + int(r.SmallNumber())
	}
	return int(r.Constrained(0, int64(root-1)))
}

// Choice reads a CHOICE index. For an extension alternative it returns
// root + its extension index and extension true; the caller then reads the
// value with OpenType.
func (r *Reader) Choice(root int, extensible bool) (index int, extension bool) {
	if extensible && r.Bit() {
		return root + int(r.SmallNumber()), true
	}
	return int(r.Constrained(0, int64(root-1))), false
}

// BitString reads a BIT STRING (SIZE (lb..ub)), at most 64 bits: the value
// and its length.
func (r *Reader) BitString(lb, ub int) (uint64, uint) {
	n := uint(r.ConstrainedLength(lb, ub))
	return r.Bits(n), n
}

// OpenType reads the octets of an open type value.
func (r *Reader) OpenType() []byte {
	n := r.Length()
	if r.err != nil {
		return nil
	}
	if r.Remaining() < uint(n)*8 {
		r.Fail(ErrShort)
		return nil
	}
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(r.Bits(8))
	}
	return out
}

// Extensions reads the extension additions of a SEQUENCE whose extension
// bit was set: one complete encoding per addition, nil when absent.
func (r *Reader) Extensions(present bool) [][]byte {
	if !present {
		return nil
	}
	n := int(r.SmallNumber()) + 1
	if r.err != nil {
		return nil
	}
	if r.Remaining() < uint(n) {
		r.Fail(ErrShort)
		return nil
	}
	has := make([]bool, n)
	for i := range has {
		has[i] = r.Bit()
	}
	out := make([][]byte, n)
	for i, h := range has {
		if h {
			out[i] = r.OpenType()
		}
	}
	return out
}

// Group returns extension addition i of groups, nil when absent.
func Group(groups [][]byte, i int) []byte {
	if i < len(groups) {
		return groups[i]
	}
	return nil
}
