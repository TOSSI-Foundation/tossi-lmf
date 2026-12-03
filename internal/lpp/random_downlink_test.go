// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package lpp

import (
	"encoding/hex"
	"encoding/json"
	"math/rand/v2"
	"os"
	"testing"
)

// randomDownlink is a random message of the kinds the LMF sends. Values
// stay within the ASN.1 constraints; the encoder must accept every one.
func randomDownlink(r *rand.Rand) *Message {
	ptr := func(v int) *int { return &v }
	maybe := func() bool { return r.IntN(2) == 0 }
	m := &Message{Transaction: &TransactionID{Initiator: InitiatorLocationServer, Number: r.IntN(256)}, EndTransaction: maybe()}
	if r.IntN(5) > 0 {
		m.SequenceNumber = ptr(r.IntN(256))
	}
	if maybe() {
		m.Ack = &Acknowledgement{Requested: maybe()}
	}
	switch r.IntN(4) {
	case 0:
		m.Body = &RequestCapabilities{MultiRTT: maybe()}
	case 1:
		req := &RequestLocationInformation{Type: LocationInformationType(r.IntN(2))}
		if maybe() {
			req.ResponseTime = 1 + r.IntN(128)
		}
		if r.IntN(5) > 0 {
			q := &MultiRTTRequest{MeasurementInfo: maybe(), AssistanceAvailability: maybe(), NTN: maybe()}
			if maybe() {
				q.MaxPerTRP = 1 + r.IntN(4)
			}
			if maybe() {
				q.Granularity = ptr(r.IntN(6))
			}
			req.MultiRTT = q
		}
		m.Body = req
	case 2:
		a := &DLPRSAssistance{ReferenceID: r.IntN(256)}
		for range 1 + r.IntN(2) {
			l := PRSFrequencyLayer{SCS: r.IntN(4), Bandwidth: 1 + r.IntN(63), StartPRB: r.IntN(2177), PointA: r.IntN(maxARFCN + 1), CombSize: r.IntN(4), ExtendedCP: maybe()}
			for range 1 + r.IntN(3) {
				t := PRSTRP{DLPRSID: r.IntN(256), SFNOffset: r.IntN(1024), SubframeOffset: r.IntN(10), ExpectedRSTD: r.IntN(7683) - 3841, RSTDUncertainty: r.IntN(247)}
				if maybe() {
					t.PCI = ptr(r.IntN(maxPCI + 1))
				}
				if maybe() {
					t.ARFCN = ptr(r.IntN(maxARFCN + 1))
				}
				for range 1 + r.IntN(maxSetsPerTRP) {
					periods := prsPeriodsSCS[l.SCS]
					p := periods[r.IntN(len(periods))]
					s := PRSSet{ID: r.IntN(maxResourceSetID + 1), PeriodSlots: p, SlotOffset: r.IntN(p), Symbols: r.IntN(5), Power: r.IntN(111) - 60}
					if maybe() {
						s.Repetition = ptr(r.IntN(6))
						if maybe() {
							s.TimeGap = ptr(r.IntN(6))
						}
					}
					comb := [...]int{2, 4, 6, 12}[l.CombSize]
					for range 1 + r.IntN(3) {
						s.Resources = append(s.Resources, PRSResourceInfo{ID: r.IntN(maxResourceID + 1), SequenceID: r.IntN(4096), REOffset: r.IntN(comb), SlotOffset: r.IntN(512), SymbolOffset: r.IntN(13)})
					}
					t.Sets = append(t.Sets, s)
				}
				l.TRPs = append(l.TRPs, t)
			}
			a.Layers = append(a.Layers, l)
		}
		m.Body = &ProvideAssistanceData{MultiRTT: a}
	case 3:
		if maybe() {
			m.Body = &Abort{Cause: ptr(r.IntN(4))}
		} else {
			m.Body = &Error{Cause: ptr(r.IntN(5))}
		}
	}
	return m
}

// Writes random downlink messages with their encodings to $LPP_RANDOM_OUT
// for tools/lpp-check-downlink.py, which decodes them with pycrate. Always
// checks that every one encodes, and that those the LMF also reads decode
// back to the same encoding.
func TestRandomDownlink(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 9))
	type entry struct {
		PDU  string
		Kind string
		Msg  *Message
	}
	var out []entry
	for range 600 {
		m := randomDownlink(r)
		b, err := Encode(m)
		if err != nil {
			t.Fatalf("%s: %v", Name(m.Body), err)
		}
		back, err := Decode(b)
		if err != nil {
			t.Fatalf("%s %x: %v", Name(m.Body), b, err)
		}
		// The LMF reads only what UEs send: downlink-only bodies come back
		// unrecognised and are left to the pycrate check.
		if _, unread := back.Body.(*Unrecognised); !unread {
			again, err := Encode(back)
			if err != nil || hex.EncodeToString(again) != hex.EncodeToString(b) {
				t.Fatalf("%s %x: decoded and encoded again as %x (%v)", Name(m.Body), b, again, err)
			}
		}
		out = append(out, entry{hex.EncodeToString(b), Name(m.Body), m})
	}
	if path := os.Getenv("LPP_RANDOM_OUT"); path != "" {
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
