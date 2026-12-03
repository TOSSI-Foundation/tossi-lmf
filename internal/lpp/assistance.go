// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package lpp

import (
	"fmt"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/uper"
)

// ProvideAssistanceData is a ProvideAssistanceData (clause 6.3.4) with the
// NR Multi-RTT DL-PRS assistance data (clause 6.5.12.2, 6.4.3).
type ProvideAssistanceData struct {
	MultiRTT *DLPRSAssistance
}

// DLPRSAssistance is an NR-DL-PRS-AssistanceData-r16: the reference TRP and
// the DL-PRS of every TRP, per positioning frequency layer.
type DLPRSAssistance struct {
	ReferenceID int // dl-PRS-ID of the reference TRP
	Layers      []PRSFrequencyLayer
}

// PRSFrequencyLayer is an NR-DL-PRS-PositioningFrequencyLayer-r16 with its
// TRPs.
type PRSFrequencyLayer struct {
	SCS        int // 0 kHz15, 1 kHz30, 2 kHz60, 3 kHz120
	Bandwidth  int // 1..63
	StartPRB   int
	PointA     int
	CombSize   int // 0 n2, 1 n4, 2 n6, 3 n12
	ExtendedCP bool
	TRPs       []PRSTRP
}

// PRSTRP is an NR-DL-PRS-AssistanceDataPerTRP-r16.
type PRSTRP struct {
	DLPRSID int
	PCI     *int
	ARFCN   *int
	// SFNOffset and SubframeOffset are nr-DL-PRS-SFN0-Offset: how far this
	// TRP's SFN 0 is from the reference TRP's.
	SFNOffset, SubframeOffset int
	ExpectedRSTD              int // -3841..3841
	RSTDUncertainty           int // 0..246
	Sets                      []PRSSet
}

// PRSSet is an NR-DL-PRS-ResourceSet-r16 without muting.
type PRSSet struct {
	ID          int
	PeriodSlots int
	SlotOffset  int
	// Repetition is the dl-PRS-ResourceRepetitionFactor index (0 n2 .. 5
	// n32), nil for no repetition; TimeGap (0 s1 .. 5 s32) goes with it.
	Repetition *int
	TimeGap    *int
	Symbols    int // 0 n2, 1 n4, 2 n6, 3 n12, 4 n1
	Power      int // dBm, -60..50
	Resources  []PRSResourceInfo
}

// PRSResourceInfo is an NR-DL-PRS-Resource-r16 without QCL information.
type PRSResourceInfo struct {
	ID, SequenceID, REOffset, SlotOffset, SymbolOffset int
}

// prsPeriodsSCS are the dl-PRS-Periodicity alternatives per subcarrier
// spacing, in slots.
var prsPeriodsSCS = [4][]int{
	{4, 5, 8, 10, 16, 20, 32, 40, 64, 80, 160, 320, 640, 1280, 2560, 5120, 10240},
	{8, 10, 16, 20, 32, 40, 64, 80, 128, 160, 320, 640, 1280, 2560, 5120, 10240, 20480},
	{16, 20, 32, 40, 64, 80, 128, 160, 256, 320, 640, 1280, 2560, 5120, 10240, 20480, 40960},
	{32, 40, 64, 80, 128, 160, 256, 320, 512, 640, 1280, 2560, 5120, 10240, 20480, 40960, 81920},
}

const (
	maxFreqLayers  = 4
	maxTRPsPerFreq = 64
	maxSetsPerTRP  = 2
	maxResources   = 64
)

func (m *ProvideAssistanceData) encode(w *uper.Writer) {
	w.Bit(m.MultiRTT != nil)
	w.Bits(0, 4) // commonIEs, a-gnss, otdoa, epdu
	if m.MultiRTT == nil {
		return
	}
	g := encodeGroup(w, func(g *uper.Writer) {
		g.Bits(0b100, 3) // nr-Multi-RTT, nr-DL-AoD, nr-DL-TDOA
		g.Bit(false)     // NR-Multi-RTT-ProvideAssistanceData-r16 extension bit
		g.Bits(0b100, 3) // assistance data, selected index list, error
		m.MultiRTT.encode(g)
	})
	w.Extensions([][]byte{nil, g, nil}) // the r14, r16 and r18 groups
}

func (a *DLPRSAssistance) encode(w *uper.Writer) {
	w.Bit(false) // extension bit
	w.Bit(false) // nr-SSB-Config
	// DL-PRS-ID-Info-r16 of the reference TRP: no resource list or set.
	w.Bits(0b00, 2)
	w.Constrained(int64(a.ReferenceID), 0, 255)
	w.ConstrainedLength(len(a.Layers), 1, maxFreqLayers)
	for i := range a.Layers {
		a.Layers[i].encode(w)
	}
}

func (l *PRSFrequencyLayer) encode(w *uper.Writer) {
	w.Bit(false) // NR-DL-PRS-AssistanceDataPerFreq-r16 extension bit
	w.Bit(false) // NR-DL-PRS-PositioningFrequencyLayer-r16 extension bit
	w.Enumerated(l.SCS, 4, true)
	w.Constrained(int64(l.Bandwidth), 1, 63)
	w.Constrained(int64(l.StartPRB), 0, 2176)
	w.Constrained(int64(l.PointA), 0, maxARFCN)
	w.Enumerated(l.CombSize, 4, true)
	cp := 0
	if l.ExtendedCP {
		cp = 1
	}
	w.Enumerated(cp, 2, true)
	w.ConstrainedLength(len(l.TRPs), 1, maxTRPsPerFreq)
	for i := range l.TRPs {
		l.TRPs[i].encode(w, l)
	}
}

func (t *PRSTRP) encode(w *uper.Writer, l *PRSFrequencyLayer) {
	w.Bit(false) // extension bit
	w.Bit(t.PCI != nil)
	w.Bit(false) // nr-CellGlobalID
	w.Bit(t.ARFCN != nil)
	w.Constrained(int64(t.DLPRSID), 0, 255)
	if t.PCI != nil {
		w.Constrained(int64(*t.PCI), 0, maxPCI)
	}
	if t.ARFCN != nil {
		w.Constrained(int64(*t.ARFCN), 0, maxARFCN)
	}
	w.Bit(false) // NR-DL-PRS-SFN0-Offset-r16 extension bit
	w.Constrained(int64(t.SFNOffset), 0, 1023)
	w.Constrained(int64(t.SubframeOffset), 0, 9)
	w.Constrained(int64(t.ExpectedRSTD), -3841, 3841)
	w.Constrained(int64(t.RSTDUncertainty), 0, 246)
	w.Bit(false) // NR-DL-PRS-Info-r16 extension bit
	w.ConstrainedLength(len(t.Sets), 1, maxSetsPerTRP)
	for i := range t.Sets {
		t.Sets[i].encode(w, l)
	}
}

func (s *PRSSet) encode(w *uper.Writer, l *PRSFrequencyLayer) {
	w.Bit(false) // extension bit
	w.Bit(s.Repetition != nil)
	w.Bit(s.Repetition != nil && s.TimeGap != nil)
	w.Bits(0, 2) // muting options 1 and 2
	w.Constrained(int64(s.ID), 0, maxResourceSetID)
	periods := prsPeriodsSCS[min(max(l.SCS, 0), 3)]
	index := -1
	for i, p := range periods {
		if p == s.PeriodSlots {
			index = i
		}
	}
	if index < 0 || l.SCS < 0 || l.SCS > 3 {
		w.Fail(fmt.Errorf("%w: DL-PRS periodicity %d slots at SCS index %d", uper.ErrRange, s.PeriodSlots, l.SCS))
		return
	}
	w.Choice(l.SCS, 4, true)
	w.Choice(index, len(periods), true)
	w.Constrained(int64(s.SlotOffset), 0, int64(s.PeriodSlots-1))
	if s.Repetition != nil {
		w.Enumerated(*s.Repetition, 6, true)
		if s.TimeGap != nil {
			w.Enumerated(*s.TimeGap, 6, true)
		}
	}
	w.Enumerated(s.Symbols, 4, true)
	w.Constrained(int64(s.Power), -60, 50)
	w.ConstrainedLength(len(s.Resources), 1, maxResources)
	for _, r := range s.Resources {
		w.Bit(false) // extension bit
		w.Bit(false) // dl-PRS-QCL-Info
		w.Constrained(int64(r.ID), 0, maxResourceID)
		w.Constrained(int64(r.SequenceID), 0, 4095)
		comb := [...]int64{2, 4, 6, 12}[min(max(l.CombSize, 0), 3)]
		w.Choice(l.CombSize, 4, true)
		w.Constrained(int64(r.REOffset), 0, comb-1)
		w.Constrained(int64(r.SlotOffset), 0, 511)
		w.Constrained(int64(r.SymbolOffset), 0, 12)
	}
}
