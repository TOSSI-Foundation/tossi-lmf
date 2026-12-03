// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrppa

import (
	"fmt"
	"math"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/aper"
)

// Encoders for the gNB side of the uplink procedures. The LMF does not send
// these messages; they let tests stand in for a gNB.

// Encode returns the NRPPa PDU.
func (m *TRPInformationResponse) Encode() ([]byte, error) {
	if len(m.TRPs) == 0 {
		return nil, fmt.Errorf("nrppa: TRP information response without TRPs")
	}
	b := ieBuilder{}
	b.add(IDTRPInformationListTRPResp, Ignore, func(w *aper.Writer) {
		w.Length(len(m.TRPs), 1, maxTRPs)
		for _, t := range m.TRPs {
			w.Bit(false)
			w.Bit(false)
			writeTRPInformation(w, t)
		}
	})
	return b.pdu(SuccessfulOutcome, ProcTRPInformationExchange, Reject, m.TransactionID)
}

func writeTRPInformation(w *aper.Writer, t TRP) {
	w.Bit(false)
	w.Bit(false)
	writeTRPID(w, t.ID)
	n := 0
	for _, set := range []bool{t.PCI != nil, t.CGI != nil, t.ARFCN != nil, t.Position != nil, len(t.PRS) > 0, t.SFNInitialisationTime != nil} {
		if set {
			n++
		}
	}
	w.Length(n, 1, maxTRPInfoTypes)
	if t.PCI != nil {
		w.Constrained(0, 0, 8)
		w.Constrained(int64(*t.PCI), 0, 1007)
	}
	if t.CGI != nil {
		w.Constrained(1, 0, 8)
		writeCGINR(w, *t.CGI)
	}
	if t.ARFCN != nil {
		w.Constrained(2, 0, 8)
		w.Constrained(int64(*t.ARFCN), 0, 3279165)
	}
	if len(t.PRS) > 0 {
		w.Constrained(3, 0, 8)
		writePRSConfiguration(w, t.PRS)
	}
	if t.SFNInitialisationTime != nil {
		w.Constrained(5, 0, 8)
		w.FixedBitString(*t.SFNInitialisationTime, 64)
	}
	if t.Position != nil {
		w.Constrained(7, 0, 8)
		w.Bits(0, 3) // no extensions, no DL-PRS coordinates, no iE-Extensions
		w.Constrained(0, 0, 2)
		w.Bits(0, 2)
		w.Constrained(1, 0, 2) // high accuracy position
		writeHighAccuracyPosition(w, *t.Position)
	}
}

// writePRSConfiguration writes a PRSConfiguration without muting or QCL.
func writePRSConfiguration(w *aper.Writer, sets []PRSResourceSet) {
	w.Bits(0, 2) // extension bit, iE-Extensions
	w.Length(len(sets), 1, maxPRSResourceSets)
	for _, s := range sets {
		w.Bits(0, 3) // extension bit, pRSMuting, iE-Extensions
		w.Constrained(int64(s.ID), 0, 7)
		w.Enumerated(s.SubcarrierSpacing, 4, true)
		w.Constrained(int64(s.Bandwidth), 1, 63)
		w.Constrained(int64(s.StartPRB), 0, 2176)
		w.Constrained(int64(s.PointA), 0, 3279165)
		w.Enumerated(s.CombSize, 4, true)
		cp := 0
		if s.ExtendedCP {
			cp = 1
		}
		w.Enumerated(cp, 2, true)
		w.Enumerated(s.Periodicity, prsPeriodRoots, true)
		w.ExtConstrained(int64(s.SlotOffset), 0, 81919)
		w.Enumerated(s.Repetition, 7, true)
		w.Enumerated(s.TimeGap, 6, true)
		w.Enumerated(s.Symbols, 4, true)
		w.Constrained(int64(s.TransmitPower), -60, 50)
		w.Length(len(s.Resources), 1, maxPRSResources)
		for _, r := range s.Resources {
			w.Bits(0, 3) // extension bit, qCLInfo, iE-Extensions
			w.Constrained(int64(r.ID), 0, 63)
			w.Constrained(int64(r.SequenceID), 0, 4095)
			w.ExtConstrained(int64(r.REOffset), 0, 11)
			w.Constrained(int64(r.SlotOffset), 0, 511)
			w.Constrained(int64(r.SymbolOffset), 0, 12)
		}
	}
}

func writeCGINR(w *aper.Writer, c CGI) {
	w.Bit(false)
	w.Bit(false)
	w.OctetString(c.PLMN[:], 3, 3)
	w.FixedBitString(c.CellID, 36)
}

func writeHighAccuracyPosition(w *aper.Writer, p TRPPosition) {
	w.Bit(false)
	w.Bit(false)
	// The poles and 180 degrees east are one step past the range: they take
	// its last value, as gNBs encode them.
	clamp := func(v float64) int64 { return int64(math.Min(math.Max(math.Floor(v), -2147483648), 2147483647)) }
	w.Constrained(clamp(p.Latitude*(1<<31)/90), -2147483648, 2147483647)
	w.Constrained(clamp(p.Longitude*(1<<31)/180), -2147483648, 2147483647)
	w.Constrained(int64(math.Round(p.Altitude*100)), -64000, 1280000)
	k := 0
	for k < 255 && highAccuracyUncertainty(k) < p.Uncertainty {
		k++
	}
	w.Constrained(int64(k), 0, 255)
	w.Constrained(int64(k), 0, 255)
	w.Constrained(0, 0, 179)
	w.Constrained(68, 0, 100)
	w.Constrained(0, 0, 255)
	w.Constrained(68, 0, 100)
}

// Encode returns the NRPPa PDU.
func (m *TRPInformationFailure) Encode() ([]byte, error) {
	return failurePDU(ProcTRPInformationExchange, m.TransactionID, nil, m.Cause)
}

// Encode returns the NRPPa PDU.
func (m *PositioningInformationResponse) Encode() ([]byte, error) {
	b := ieBuilder{}
	if len(m.SRSConfiguration) > 0 {
		b.addRaw(IDSRSConfiguration, m.SRSConfiguration)
	}
	if len(m.SFNInitialisation) > 0 {
		b.addRaw(IDSFNInitialisationTime, m.SFNInitialisation)
	}
	return b.pdu(SuccessfulOutcome, ProcPositioningInformationExch, Reject, m.TransactionID)
}

// Encode returns the NRPPa PDU.
func (m *PositioningInformationFailure) Encode() ([]byte, error) {
	return failurePDU(ProcPositioningInformationExch, m.TransactionID, nil, m.Cause)
}

// Encode returns the NRPPa PDU.
func (m *PositioningActivationResponse) Encode() ([]byte, error) {
	p := &PDU{Type: SuccessfulOutcome, ProcedureCode: ProcPositioningActivation, Criticality: Reject, TransactionID: m.TransactionID}
	return p.Encode()
}

// Encode returns the NRPPa PDU.
func (m *PositioningActivationFailure) Encode() ([]byte, error) {
	return failurePDU(ProcPositioningActivation, m.TransactionID, nil, m.Cause)
}

// Encode returns the NRPPa PDU.
func (m *MeasurementFailure) Encode() ([]byte, error) {
	id := m.LMFMeasurementID
	return failurePDU(ProcMeasurement, m.TransactionID, &id, m.Cause)
}

func failurePDU(code, transactionID int, lmfMeasurementID *int, cause Cause) ([]byte, error) {
	b := ieBuilder{}
	if lmfMeasurementID != nil {
		b.add(IDLMFMeasurementID, Reject, func(w *aper.Writer) { writeMeasurementID(w, *lmfMeasurementID) })
	}
	b.add(IDCause, Ignore, func(w *aper.Writer) { writeCause(w, cause) })
	return b.pdu(UnsuccessfulOutcome, code, Reject, transactionID)
}

// Encode returns the NRPPa PDU: a MEASUREMENT RESPONSE, or a MEASUREMENT
// REPORT when Report is set.
func (m *MeasurementResponse) Encode() ([]byte, error) {
	b := ieBuilder{}
	b.add(IDLMFMeasurementID, Reject, func(w *aper.Writer) { writeMeasurementID(w, m.LMFMeasurementID) })
	b.add(IDRANMeasurementID, Reject, func(w *aper.Writer) { writeMeasurementID(w, m.RANMeasurementID) })
	id, t, code, c := IDTRPMeasurementResponseList, SuccessfulOutcome, ProcMeasurement, Reject
	if m.Report {
		id, t, code, c = IDTRPMeasurementReportList, InitiatingMessage, ProcMeasurementReport, Ignore
	}
	if len(m.TRPs) > 0 || m.Report {
		b.add(id, Reject, func(w *aper.Writer) { writeTRPMeasurementList(w, m.TRPs) })
	}
	return b.pdu(t, code, c, m.TransactionID)
}

func writeTRPMeasurementList(w *aper.Writer, trps []TRPMeasurement) {
	w.Length(len(trps), 1, maxNoOfMeasTRPs)
	for _, t := range trps {
		w.Bit(false)
		w.Bit(t.Cell != nil)
		writeTRPID(w, t.TRPID)
		w.Length(len(t.Results), 1, maxNoPosMeas)
		for _, r := range t.Results {
			writeTRPResult(w, r)
		}
		if t.Cell != nil {
			cell, err := aper.Encode(func(w *aper.Writer) { writeCGINR(w, *t.Cell) })
			if err != nil {
				w.Fail(err)
				return
			}
			w.Length(1, 1, maxProtocolExtensions)
			writeField(w, IE{ID: IDCellID, Criticality: Ignore, Value: cell})
		}
	}
}

func writeTRPResult(w *aper.Writer, r TRPResult) {
	w.Bit(false)
	w.Bit(r.Quality != nil)
	w.Bit(r.BeamSSB != nil)
	w.Bit(false)
	switch r.Type {
	case MeasULAoA:
		w.Constrained(0, 0, 4)
		a := r.AoA
		w.Bit(false)
		w.Bit(a.Zenith != nil)
		w.Bit(a.LCS != nil)
		w.Bit(false)
		w.Constrained(int64(a.Azimuth), 0, 3599)
		if a.Zenith != nil {
			w.Constrained(int64(*a.Zenith), 0, 1799)
		}
		if a.LCS != nil {
			w.Bits(0, 2)
			w.Constrained(int64(a.LCS.Alpha), 0, 3599)
			w.Constrained(int64(a.LCS.Beta), 0, 3599)
			w.Constrained(int64(a.LCS.Gamma), 0, 3599)
		}
	case MeasULSRSRSRP:
		w.Constrained(1, 0, 4)
		w.Constrained(int64(*r.RSRP), 0, 126)
	case MeasULRTOA, MeasGNBRxTxTimeDiff:
		choice := int64(2) // uL-RTOA
		if r.Type == MeasGNBRxTxTimeDiff {
			choice = 3
		}
		w.Constrained(choice, 0, 4)
		w.Bits(0, 3) // no extensions, no additional paths, no iE-extensions
		w.Constrained(int64(r.RTOA.K), 0, 6)
		w.Constrained(int64(r.RTOA.Value), 0, timingRanges[r.RTOA.K])
	default:
		w.Fail(fmt.Errorf("nrppa: TRP result type %d", r.Type))
		return
	}
	w.Bits(0, 3) // time stamp: no extensions, no measurement time, no iE-Extension
	w.Constrained(int64(r.SFN), 0, 1023)
	scs := 0
	for scs < 3 && slotSCS[scs] != r.SCS {
		scs++
	}
	w.Constrained(int64(scs), 0, 4)
	w.Constrained(int64(r.Slot), 0, int64(10<<scs)-1)
	if r.Quality != nil {
		if r.Quality.Timing {
			w.Constrained(0, 0, 2)
			w.Bits(0, 2)
			w.Constrained(int64(r.Quality.Value), 0, 31)
			res := 0
			for res < 3 && timingResolutions[res] != r.Quality.Resolution {
				res++
			}
			w.Enumerated(res, 4, true)
		} else {
			w.Constrained(1, 0, 2)
			w.Bits(0, 3)
			w.Constrained(int64(r.Quality.Value), 0, 255)
			w.Enumerated(0, 1, true)
		}
	}
	if r.BeamSSB != nil {
		w.Bits(0b00010, 5) // no extensions, SSB index only
		w.Constrained(int64(*r.BeamSSB), 0, 63)
	}
}
