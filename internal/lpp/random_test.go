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

type randomTimeStamp struct {
	DLPRSID, SFN, SCS, Slot int
	PCI, ARFCN              *int
}

type randomElement struct {
	DLPRSID       int
	K             int
	Value         int64
	PCI, ARFCN    *int
	ResourceID    *int
	ResourceSetID *int
	RSRP          *int
	CGI           *NCGI
	TimeStamp     randomTimeStamp
	Quality       TimingQuality
	NTN           *NTNRxTx
}

type randomPDU struct {
	PDU          string
	Transaction  int
	End          bool
	Sequence     *int
	AckRequested *bool
	NTAOffset    *int
	Elements     []randomElement
}

func sameInt(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// PDUs from pycrate with random values, optional and extension fields
// (testdata/random_pli.json, tools/lpp-random.py): every value the LMF reads
// comes out as encoded, whatever it has to read past.
func TestDecodeRandomProvideLocationInformation(t *testing.T) {
	raw, err := os.ReadFile("testdata/random_pli.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []randomPDU
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 100 {
		t.Fatalf("%d cases", len(cases))
	}
	for i, c := range cases {
		b, err := hex.DecodeString(c.PDU)
		if err != nil {
			t.Fatal(err)
		}
		m, err := Decode(b)
		if err != nil {
			t.Errorf("case %d: %v (%s)", i, err, c.PDU)
			continue
		}
		if m.Transaction == nil || m.Transaction.Number != c.Transaction || m.EndTransaction != c.End || !sameInt(m.SequenceNumber, c.Sequence) {
			t.Errorf("case %d: header %+v %v %v", i, m.Transaction, m.EndTransaction, m.SequenceNumber)
		}
		if (m.Ack != nil) != (c.AckRequested != nil) || (m.Ack != nil && m.Ack.Requested != *c.AckRequested) {
			t.Errorf("case %d: ack %+v, want %v", i, m.Ack, c.AckRequested)
		}
		p, ok := m.Body.(*ProvideLocationInformation)
		if !ok || p.MultiRTT == nil {
			t.Errorf("case %d: body %T", i, m.Body)
			continue
		}
		if !sameInt(p.MultiRTT.NTAOffset, c.NTAOffset) {
			t.Errorf("case %d: NTA offset %v, want %v", i, p.MultiRTT.NTAOffset, c.NTAOffset)
		}
		if len(p.MultiRTT.Elements) != len(c.Elements) {
			t.Errorf("case %d: %d elements, want %d", i, len(p.MultiRTT.Elements), len(c.Elements))
			continue
		}
		for j, w := range c.Elements {
			g := p.MultiRTT.Elements[j]
			ts := g.TimeStamp
			bad := g.DLPRSID != w.DLPRSID || g.RxTx.K != w.K || g.RxTx.Value != w.Value ||
				!sameInt(g.PCI, w.PCI) || !sameInt(g.ARFCN, w.ARFCN) || !sameInt(g.ResourceID, w.ResourceID) ||
				!sameInt(g.ResourceSetID, w.ResourceSetID) || !sameInt(g.RSRP, w.RSRP) ||
				ts.DLPRSID != w.TimeStamp.DLPRSID || ts.SFN != w.TimeStamp.SFN || ts.SCS != w.TimeStamp.SCS || ts.Slot != w.TimeStamp.Slot ||
				!sameInt(ts.PCI, w.TimeStamp.PCI) || !sameInt(ts.ARFCN, w.TimeStamp.ARFCN) ||
				g.Quality != w.Quality ||
				(g.NTN == nil) != (w.NTN == nil) || (g.NTN != nil && *g.NTN != *w.NTN) ||
				(g.CGI == nil) != (w.CGI == nil) || (g.CGI != nil && *g.CGI != *w.CGI)
			if bad {
				t.Errorf("case %d element %d:\n got  %+v\n want %+v", i, j, g, w)
			}
		}
	}
}
