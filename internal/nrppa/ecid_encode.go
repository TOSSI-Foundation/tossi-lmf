// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrppa

import (
	"errors"
	"fmt"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/aper"
)

// Encoders for the gNB side of E-CID. The LMF does not send these messages;
// they let tests stand in for a gNB.

// Encode returns the NRPPa PDU.
func (m *ECIDInitiationResponse) Encode() ([]byte, error) {
	ies, err := measurementIDs(m.LMFMeasurementID, m.RANMeasurementID)
	if err != nil {
		return nil, err
	}
	if m.Result != nil {
		ie, ieErr := newIE(IDECIDMeasurementResult, Ignore, func(w *aper.Writer) { writeECIDResult(w, m.Result) })
		if ieErr != nil {
			return nil, ieErr
		}
		ies = append(ies, ie)
	}
	if ies, err = appendCellPortion(ies, m.CellPortionID); err != nil {
		return nil, err
	}
	p := &PDU{Type: SuccessfulOutcome, ProcedureCode: ProcECIDMeasurementInitiation, Criticality: Reject, TransactionID: m.TransactionID, IEs: ies}
	return p.Encode()
}

// Encode returns the NRPPa PDU.
func (m *ECIDInitiationFailure) Encode() ([]byte, error) {
	lmf, err1 := newIE(IDLMFUEMeasurementID, Reject, func(w *aper.Writer) { writeMeasID(w, m.LMFMeasurementID) })
	cause, err2 := newIE(IDCause, Ignore, func(w *aper.Writer) { writeCause(w, m.Cause) })
	if err := errors.Join(err1, err2); err != nil {
		return nil, err
	}
	p := &PDU{Type: UnsuccessfulOutcome, ProcedureCode: ProcECIDMeasurementInitiation, Criticality: Reject, TransactionID: m.TransactionID, IEs: []IE{lmf, cause}}
	return p.Encode()
}

// Encode returns the NRPPa PDU.
func (m *ECIDReport) Encode() ([]byte, error) {
	ies, err := measurementIDs(m.LMFMeasurementID, m.RANMeasurementID)
	if err != nil {
		return nil, err
	}
	ie, err := newIE(IDECIDMeasurementResult, Ignore, func(w *aper.Writer) { writeECIDResult(w, &m.Result) })
	if err != nil {
		return nil, err
	}
	if ies, err = appendCellPortion(append(ies, ie), m.CellPortionID); err != nil {
		return nil, err
	}
	p := &PDU{Type: InitiatingMessage, ProcedureCode: ProcECIDMeasurementReport, Criticality: Ignore, TransactionID: m.TransactionID, IEs: ies}
	return p.Encode()
}

// Encode returns the NRPPa PDU.
func (m *ECIDFailureIndication) Encode() ([]byte, error) {
	ies, err := measurementIDs(m.LMFMeasurementID, m.RANMeasurementID)
	if err != nil {
		return nil, err
	}
	cause, err := newIE(IDCause, Ignore, func(w *aper.Writer) { writeCause(w, m.Cause) })
	if err != nil {
		return nil, err
	}
	p := &PDU{Type: InitiatingMessage, ProcedureCode: ProcECIDMeasurementFailureInd, Criticality: Ignore, TransactionID: m.TransactionID, IEs: append(ies, cause)}
	return p.Encode()
}

func measurementIDs(lmfID, ranID int) ([]IE, error) {
	lmf, err1 := newIE(IDLMFUEMeasurementID, Reject, func(w *aper.Writer) { writeMeasID(w, lmfID) })
	ran, err2 := newIE(IDRANUEMeasurementID, Reject, func(w *aper.Writer) { writeMeasID(w, ranID) })
	return []IE{lmf, ran}, errors.Join(err1, err2)
}

func appendCellPortion(ies []IE, id *int) ([]IE, error) {
	if id == nil {
		return ies, nil
	}
	ie, err := newIE(IDCellPortionID, Ignore, func(w *aper.Writer) { w.ExtConstrained(int64(*id), 0, 4095) })
	return append(ies, ie), err
}

func writeECIDResult(w *aper.Writer, res *ECIDResult) {
	w.Bit(false)
	w.Bit(res.AccessPoint != nil)
	w.Bit(len(res.Measured) > 0)
	w.Bit(false) // no iE-Extensions
	writeNgRanCGI(w, res.ServingCell)
	w.OctetString(res.TAC[:], 3, 3)
	if res.AccessPoint != nil {
		writeAccessPointPosition(w, *res.AccessPoint)
	}
	if len(res.Measured) > 0 {
		w.Length(len(res.Measured), 1, maxNoMeas)
		for _, m := range res.Measured {
			writeMeasuredResult(w, m)
		}
	}
}

func writeNgRanCGI(w *aper.Writer, c CGI) {
	w.Bit(false)
	w.Bit(false)
	w.OctetString(c.PLMN[:], 3, 3)
	if c.EUTRA {
		w.Constrained(0, 0, 2)
		w.FixedBitString(c.CellID, 28)
		return
	}
	w.Constrained(1, 0, 2)
	w.FixedBitString(c.CellID, 36)
}

func writeAccessPointPosition(w *aper.Writer, a AccessPointPosition) {
	enum := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	w.Bit(false)
	w.Bit(false)
	w.Enumerated(enum(a.South), 2, false)
	w.Constrained(int64(a.Latitude), 0, 8388607)
	w.Constrained(int64(a.Longitude), -8388608, 8388607)
	w.Enumerated(enum(a.Depth), 2, false)
	w.Constrained(int64(a.Altitude), 0, 32767)
	w.Constrained(int64(a.UncertaintySemiMajor), 0, 127)
	w.Constrained(int64(a.UncertaintySemiMinor), 0, 127)
	w.Constrained(int64(a.OrientationOfMajorAxis), 0, 179)
	w.Constrained(int64(a.UncertaintyAltitude), 0, 127)
	w.Constrained(int64(a.Confidence), 0, 100)
}

func writeMeasuredResult(w *aper.Writer, m MeasuredResult) {
	extension := func(id int, f func(*aper.Writer)) {
		value, err := aper.Encode(f)
		if err != nil {
			w.Fail(err)
			return
		}
		w.Constrained(5, 0, 5)
		writeField(w, IE{ID: id, Criticality: Ignore, Value: value})
	}
	switch m.Quantity {
	case QuantityAngleOfArrival:
		w.Constrained(0, 0, 5)
		w.Constrained(int64(m.Value), 0, 719)
	case QuantityTimingAdvanceType1, QuantityTimingAdvanceType2:
		w.Constrained(int64(m.Quantity-QuantityTimingAdvanceType1+1), 0, 5)
		w.Constrained(int64(m.Value), 0, 7690)
	case QuantityRSRP:
		w.Constrained(3, 0, 5)
		writeEUTRAList(w, m.Cells, 97)
	case QuantityRSRQ:
		w.Constrained(4, 0, 5)
		writeEUTRAList(w, m.Cells, 34)
	case QuantitySSRSRP:
		extension(IDResultSSRSRP, func(w *aper.Writer) { writeNRList(w, m.Cells, false) })
	case QuantitySSRSRQ:
		extension(IDResultSSRSRQ, func(w *aper.Writer) { writeNRList(w, m.Cells, false) })
	case QuantityCSIRSRP:
		extension(IDResultCSIRSRP, func(w *aper.Writer) { writeNRList(w, m.Cells, true) })
	case QuantityCSIRSRQ:
		extension(IDResultCSIRSRQ, func(w *aper.Writer) { writeNRList(w, m.Cells, true) })
	case QuantityTimingAdvanceNR:
		extension(IDNRTADV, func(w *aper.Writer) { w.Constrained(int64(m.Value), 0, 7690) })
	default:
		if m.Raw == nil {
			w.Fail(fmt.Errorf("nrppa: no encoding for measured result %d", m.Quantity))
			return
		}
		w.Constrained(5, 0, 5)
		writeField(w, IE{ID: m.RawID, Criticality: Ignore, Value: m.Raw})
	}
}

func writeNRList(w *aper.Writer, cells []CellMeasurement, csi bool) {
	w.Length(len(cells), 1, maxCellReportNR)
	maxIndex := int64(63)
	if csi {
		maxIndex = 95
	}
	for _, c := range cells {
		w.Bit(false)
		w.Bit(c.CGI != nil)
		w.Bit(c.Value != nil)
		w.Bit(len(c.PerBeam) > 0)
		w.Bit(false)
		w.Constrained(int64(c.PCI), 0, 1007)
		w.Constrained(int64(c.ARFCN), 0, 3279165)
		if c.CGI != nil {
			w.Bit(false)
			w.Bit(false)
			w.OctetString(c.CGI.PLMN[:], 3, 3)
			w.FixedBitString(c.CGI.CellID, 36)
		}
		if c.Value != nil {
			w.Constrained(int64(*c.Value), 0, 127)
		}
		if len(c.PerBeam) > 0 {
			w.Length(len(c.PerBeam), 1, maxIndexes)
			for index := range maxIndex + 1 {
				v, ok := c.PerBeam[int(index)]
				if !ok {
					continue
				}
				w.Bit(false)
				w.Bit(false)
				w.Constrained(index, 0, maxIndex)
				w.Constrained(int64(v), 0, 127)
			}
		}
	}
}

func writeEUTRAList(w *aper.Writer, cells []CellMeasurement, valueMax int64) {
	w.Length(len(cells), 1, maxCellReport)
	for _, c := range cells {
		w.Bit(false)
		w.Bit(c.CGI != nil)
		w.Bit(false)
		w.ExtConstrained(int64(c.PCI), 0, 503)
		w.ExtConstrained(int64(c.ARFCN), 0, 262143)
		if c.CGI != nil {
			w.Bit(false)
			w.Bit(false)
			w.OctetString(c.CGI.PLMN[:], 3, 3)
			w.FixedBitString(c.CGI.CellID, 28)
		}
		value := 0
		if c.Value != nil {
			value = *c.Value
		}
		w.ExtConstrained(int64(value), 0, valueMax)
	}
}
