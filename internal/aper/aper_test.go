// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package aper

import (
	"encoding/hex"
	"errors"
	"testing"
)

func enc(t *testing.T, f func(*Writer)) string {
	t.Helper()
	b, err := Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// Expected octets follow X.691 clauses 10.5.7, 10.8, 11.6, 11.9 and 13.
func TestPrimitiveEncodings(t *testing.T) {
	cases := []struct {
		name string
		f    func(*Writer)
		want string
	}{
		{"range 1", func(w *Writer) { w.Constrained(5, 5, 5); w.Bits(1, 1) }, "80"},
		{"range 3 in bits", func(w *Writer) { w.Constrained(2, 0, 2) }, "80"},
		{"range 256 aligned", func(w *Writer) { w.Bit(true); w.Constrained(171, 0, 255) }, "80ab"},
		{"range 65536 two octets", func(w *Writer) { w.Constrained(0x1234, 0, 65535) }, "1234"},
		{"range > 64K, one octet", func(w *Writer) { w.Constrained(5, 0, 3279165) }, "0005"},
		{"range > 64K, three octets", func(w *Writer) { w.Constrained(368500, 0, 3279165) }, "80059f74"},
		{"negative lower bound", func(w *Writer) { w.Constrained(0, -8388608, 8388607) }, "80800000"},
		{"extension integer root", func(w *Writer) { w.ExtConstrained(15, 1, 15) }, "70"},
		{"extension integer outside", func(w *Writer) { w.ExtConstrained(200, 1, 15) }, "800200c8"},
		{"unconstrained negative", func(w *Writer) { w.Unconstrained(-1) }, "01ff"},
		{"length one octet", func(w *Writer) { w.Length(127, 0, -1) }, "7f"},
		{"length two octets", func(w *Writer) { w.Length(300, 0, -1) }, "812c"},
		{"small number", func(w *Writer) { w.SmallNumber(5) }, "0a"},
		{"small number large", func(w *Writer) { w.SmallNumber(64) }, "800140"},
		{"enumerated extension", func(w *Writer) { w.Enumerated(6, 6, true) }, "80"},
		{"fixed octets 3", func(w *Writer) { w.Bit(true); w.OctetString([]byte{1, 2, 3}, 3, 3) }, "80010203"},
		{"fixed octets 2 unaligned", func(w *Writer) { w.Bit(true); w.OctetString([]byte{0xff, 0xff}, 2, 2) }, "ffff80"},
		{"bit string 36", func(w *Writer) { w.Bit(true); w.FixedBitString(0x000066C00, 36) }, "80000066c000"},
		{"empty open type", func(w *Writer) { w.OpenType(nil) }, "0100"},
	}
	for _, c := range cases {
		if got := enc(t, c.f); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestReadBack(t *testing.T) {
	b, err := Encode(func(w *Writer) {
		w.Constrained(368500, 0, 3279165)
		w.Constrained(-5, -8388608, 8388607)
		w.ExtConstrained(200, 1, 15)
		w.Unconstrained(-300)
		w.SemiConstrained(70000, 0)
		w.Enumerated(9, 6, true)
		w.SmallNumber(100)
		w.OctetString([]byte{9, 8, 7, 6}, 0, -1)
		w.FixedBitString(0xABCDEF1, 28)
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewReader(b)
	got := []int64{
		r.Constrained(0, 3279165), r.Constrained(-8388608, 8388607), r.ExtConstrained(1, 15), r.Unconstrained(),
		r.SemiConstrained(0), int64(r.Enumerated(6, true)), int64(r.SmallNumber()),
	}
	want := []int64{368500, -5, 200, -300, 70000, 9, 100}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("value %d: %d, want %d", i, got[i], want[i])
		}
	}
	if s := r.OctetString(0, -1); hex.EncodeToString(s) != "09080706" {
		t.Errorf("octets %x", s)
	}
	if v := r.FixedBitString(28); v != 0xABCDEF1 {
		t.Errorf("bits %x", v)
	}
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
}

func TestErrors(t *testing.T) {
	if _, err := Encode(func(w *Writer) { w.Constrained(9, 0, 8) }); !errors.Is(err, ErrRange) {
		t.Errorf("out of range: %v", err)
	}
	if _, err := Encode(func(w *Writer) { w.Length(20000, 0, -1) }); !errors.Is(err, ErrFragmented) {
		t.Errorf("fragmented: %v", err)
	}
	r := NewReader([]byte{0x80})
	r.Constrained(0, 65535)
	if !errors.Is(r.Err(), ErrShort) {
		t.Errorf("short: %v", r.Err())
	}
	r = NewReader([]byte{0xff})
	if r.Constrained(0, 199); !errors.Is(r.Err(), ErrRange) {
		t.Errorf("decoded range: %v", r.Err())
	}
	if r = NewReader([]byte{0xc0, 0, 0}); r.Length(0, -1) != 0 || !errors.Is(r.Err(), ErrFragmented) {
		t.Errorf("fragment marker: %v", r.Err())
	}
}
