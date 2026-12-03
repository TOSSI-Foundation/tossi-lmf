// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package lpp

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// Whatever a UE sends, Decode returns an error or a message and does not
// panic. A decoded message the LMF can encode (it refuses values it does
// not know, such as future extension values) is stable: decoding and
// encoding it again gives the same bytes.
func FuzzDecode(f *testing.F) {
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		f.Fatal(err)
	}
	var vectors map[string]string
	if err := json.Unmarshal(raw, &vectors); err != nil {
		f.Fatal(err)
	}
	for _, h := range vectors {
		b, err := hex.DecodeString(h)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Decode(b)
		if err != nil {
			return
		}
		switch m.Body.(type) {
		case *Unrecognised, *ProvideCapabilities, *RequestAssistanceData:
			return // read from UEs only, never sent
		}
		once, err := Encode(m)
		if err != nil {
			return
		}
		back, err := Decode(once)
		if err != nil {
			t.Fatalf("%x decoded and encoded as %x, which does not decode: %v", b, once, err)
		}
		twice, err := Encode(back)
		if err != nil || hex.EncodeToString(twice) != hex.EncodeToString(once) {
			t.Fatalf("%x: encoded as %x, then as %x (%v)", b, once, twice, err)
		}
	})
}
