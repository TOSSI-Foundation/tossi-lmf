// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package uper

import (
	"bytes"
	"errors"
	"testing"
)

func TestConstrainedTakesMinimumBits(t *testing.T) {
	// 5 in 0..7 is 3 bits, 1007 in 0..1007 is 10 bits, a single value 0 bits:
	// 101 1111101111 then padding.
	b, err := Encode(func(w *Writer) {
		w.Constrained(5, 0, 7)
		w.Constrained(1007, 0, 1007)
		w.Constrained(9, 9, 9)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, []byte{0xbf, 0x78}) {
		t.Errorf("% x", b)
	}
	r := NewReader(b)
	if r.Constrained(0, 7) != 5 || r.Constrained(0, 1007) != 1007 || r.Constrained(9, 9) != 9 || r.Err() != nil {
		t.Error("read back")
	}
}

func TestEmptyEncodingIsOneOctet(t *testing.T) {
	b, err := Encode(func(*Writer) {})
	if err != nil || !bytes.Equal(b, []byte{0}) {
		t.Errorf("% x %v", b, err)
	}
}

func TestOutOfRange(t *testing.T) {
	if _, err := Encode(func(w *Writer) { w.Constrained(8, 0, 7) }); !errors.Is(err, ErrRange) {
		t.Errorf("err %v", err)
	}
	r := NewReader([]byte{0xff})
	r.Constrained(0, 4) // 3 bits, 7 > 4
	if !errors.Is(r.Err(), ErrRange) {
		t.Errorf("err %v", r.Err())
	}
}

func TestSmallNumberAndEnumerated(t *testing.T) {
	b, err := Encode(func(w *Writer) {
		w.SmallNumber(2)          // 0 000010
		w.Enumerated(1, 4, true)  // 0 01
		w.Enumerated(5, 4, true)  // 1 0 000001
		w.Enumerated(2, 3, false) // 10
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewReader(b)
	if r.SmallNumber() != 2 || r.Enumerated(4, true) != 1 || r.Enumerated(4, true) != 5 || r.Enumerated(3, false) != 2 || r.Err() != nil {
		t.Error("read back")
	}
}

func TestLengthForms(t *testing.T) {
	b, err := Encode(func(w *Writer) {
		w.Length(5)
		w.Length(300)
	})
	if err != nil || !bytes.Equal(b, []byte{0x05, 0x81, 0x2c}) {
		t.Fatalf("% x %v", b, err)
	}
	r := NewReader(b)
	if r.Length() != 5 || r.Length() != 300 {
		t.Error("read back")
	}
	if _, err := Encode(func(w *Writer) { w.Length(20000) }); !errors.Is(err, ErrFragmented) {
		t.Errorf("err %v", err)
	}
}

// An extension bit-map of a SEQUENCE with four extension groups, only the
// third present.
func TestExtensions(t *testing.T) {
	g, err := Encode(func(w *Writer) { w.Bit(true) })
	if err != nil {
		t.Fatal(err)
	}
	b, err := Encode(func(w *Writer) {
		w.Bit(true) // the extension bit of the SEQUENCE
		w.Extensions([][]byte{nil, nil, g, nil})
	})
	if err != nil {
		t.Fatal(err)
	}
	// 1, 0 000011, 0010, length 00000001, 10000000: the bit-map covers all
	// four additions, the absent last one included.
	if !bytes.Equal(b, []byte{0x83, 0x20, 0x18, 0x00}) {
		t.Errorf("% x", b)
	}
	r := NewReader(b)
	groups := r.Extensions(r.Bit())
	if len(groups) != 4 || groups[0] != nil || !bytes.Equal(Group(groups, 2), []byte{0x80}) || Group(groups, 5) != nil {
		t.Errorf("groups %x", groups)
	}
}

func TestShortInput(t *testing.T) {
	r := NewReader([]byte{0x01})
	r.Bits(9)
	if !errors.Is(r.Err(), ErrShort) {
		t.Errorf("err %v", r.Err())
	}
	if r.Bit() || r.Constrained(0, 7) != 0 {
		t.Error("reads after an error return zero")
	}
}
