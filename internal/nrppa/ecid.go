// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrppa

import (
	"errors"
	"fmt"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/aper"
)

// MeasurementQuantity is a MeasurementQuantitiesValue (clause 9.2.6). The
// first six are root values, the rest are extension values.
type MeasurementQuantity int

const (
	QuantityCellID MeasurementQuantity = iota
	QuantityAngleOfArrival
	QuantityTimingAdvanceType1
	QuantityTimingAdvanceType2
	QuantityRSRP
	QuantityRSRQ
	QuantitySSRSRP
	QuantitySSRSRQ
	QuantityCSIRSRP
	QuantityCSIRSRQ
	QuantityAngleOfArrivalNR
	QuantityTimingAdvanceNR
	QuantityUERxTxTimeDiff
	quantityRoots = 6
)

// Report characteristics (clause 9.2.5).
const (
	reportOnDemand = 0
	reportPeriodic = 1
)

// MeasurementPeriodicity values (clause 9.2.5): the index of ms120, ms240,
// ms480, ms640, ms1024, ms2048, ms5120, ms10240, min1, min6, min12, min30,
// min60, then the extensions ms20480, ms40960, extended.
const (
	PeriodicityMs120 = iota
	PeriodicityMs240
	PeriodicityMs480
	PeriodicityMs640
	PeriodicityMs1024
	PeriodicityMs2048
	PeriodicityMs5120
	PeriodicityMs10240
	PeriodicityMin1
	periodicityRoots = 13
)

// measurement ID range: UE-Measurement-ID INTEGER (1..15, ..., 16..256).
const (
	measIDRootMax = 15
	MaxMeasID     = 256
)

const (
	maxNoMeas       = 64
	maxCellReportNR = 9
	maxCellReport   = 9
	maxIndexes      = 64
)

func writeMeasID(w *aper.Writer, id int) {
	if id < 1 || id > MaxMeasID {
		w.Fail(fmt.Errorf("%w: measurement ID %d", aper.ErrRange, id))
		return
	}
	w.ExtConstrained(int64(id), 1, measIDRootMax)
}

func readMeasID(r *aper.Reader) int {
	v := r.ExtConstrained(1, measIDRootMax)
	if v < 1 || v > MaxMeasID {
		r.Fail(fmt.Errorf("%w: measurement ID %d", aper.ErrRange, v))
	}
	return int(v)
}

// ECIDInitiationRequest is an E-CID MEASUREMENT INITIATION REQUEST (clause
// 9.1.1.1): the LMF asks the serving gNB for E-CID measurements of a UE.
type ECIDInitiationRequest struct {
	TransactionID    int
	LMFMeasurementID int
	// Periodic asks for periodic reports at Periodicity instead of one
	// answer.
	Periodic    bool
	Periodicity int
	Quantities  []MeasurementQuantity
}

// Encode returns the NRPPa PDU.
func (m *ECIDInitiationRequest) Encode() ([]byte, error) {
	if len(m.Quantities) == 0 || len(m.Quantities) > maxNoMeas {
		return nil, fmt.Errorf("nrppa: %d measurement quantities", len(m.Quantities))
	}
	var ies []IE
	add := func(id int, c Criticality, f func(*aper.Writer)) error {
		ie, err := newIE(id, c, f)
		ies = append(ies, ie)
		return err
	}
	report := reportOnDemand
	if m.Periodic {
		report = reportPeriodic
	}
	errs := []error{
		add(IDLMFUEMeasurementID, Reject, func(w *aper.Writer) { writeMeasID(w, m.LMFMeasurementID) }),
		add(IDReportCharacteristics, Reject, func(w *aper.Writer) { w.Enumerated(report, 2, true) }),
	}
	if m.Periodic {
		errs = append(errs, add(IDMeasurementPeriodicity, Reject, func(w *aper.Writer) {
			w.Enumerated(m.Periodicity, periodicityRoots, true)
		}))
	}
	errs = append(errs, add(IDMeasurementQuantities, Reject, func(w *aper.Writer) {
		w.Length(len(m.Quantities), 1, maxNoMeas)
		for _, q := range m.Quantities {
			item, err := aper.Encode(func(w *aper.Writer) {
				w.Bit(false) // no extension additions
				w.Bit(false) // no iE-Extensions
				w.Enumerated(int(q), quantityRoots, true)
			})
			if err != nil {
				errs = append(errs, err)
			}
			writeField(w, IE{ID: IDMeasurementQuantitiesItem, Criticality: Reject, Value: item})
		}
	}))
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	p := &PDU{Type: InitiatingMessage, ProcedureCode: ProcECIDMeasurementInitiation, Criticality: Reject, TransactionID: m.TransactionID, IEs: ies}
	return p.Encode()
}

// ECIDTermination is an E-CID MEASUREMENT TERMINATION COMMAND (clause
// 9.1.1.6), sent by the LMF to stop periodic reports.
type ECIDTermination struct {
	TransactionID    int
	LMFMeasurementID int
	RANMeasurementID int
}

// Encode returns the NRPPa PDU.
func (m *ECIDTermination) Encode() ([]byte, error) {
	lmf, err1 := newIE(IDLMFUEMeasurementID, Reject, func(w *aper.Writer) { writeMeasID(w, m.LMFMeasurementID) })
	ran, err2 := newIE(IDRANUEMeasurementID, Reject, func(w *aper.Writer) { writeMeasID(w, m.RANMeasurementID) })
	if err := errors.Join(err1, err2); err != nil {
		return nil, err
	}
	p := &PDU{Type: InitiatingMessage, ProcedureCode: ProcECIDMeasurementTermination, Criticality: Reject, TransactionID: m.TransactionID, IEs: []IE{lmf, ran}}
	return p.Encode()
}

// AccessPointPosition is an NG-RANAccessPointPosition (clause 9.2.28): the
// antenna position in the coding of TS 23.032 "ellipsoid point with
// altitude and uncertainty ellipsoid".
type AccessPointPosition struct {
	South                  bool
	Latitude               int // 0..8388607
	Longitude              int // -8388608..8388607
	Depth                  bool
	Altitude               int // metres
	UncertaintySemiMajor   int // TS 23.032 uncertainty code
	UncertaintySemiMinor   int
	OrientationOfMajorAxis int // degrees 0..179
	UncertaintyAltitude    int
	Confidence             int
}

// Degrees returns the latitude and longitude in degrees (TS 23.032 clause
// 6.1).
func (a AccessPointPosition) Degrees() (lat, lon float64) {
	lat = float64(a.Latitude) * 90 / (1 << 23)
	if a.South {
		lat = -lat
	}
	return lat, float64(a.Longitude) * 360 / (1 << 24)
}

// AltitudeMetres returns the altitude, negative for a depth.
func (a AccessPointPosition) AltitudeMetres() float64 {
	if a.Depth {
		return -float64(a.Altitude)
	}
	return float64(a.Altitude)
}

func readAccessPointPosition(r *aper.Reader) AccessPointPosition {
	ext := r.Bit()
	hasExt := r.Bit()
	a := AccessPointPosition{
		South:                  r.Enumerated(2, false) == 1,
		Latitude:               int(r.Constrained(0, 8388607)),
		Longitude:              int(r.Constrained(-8388608, 8388607)),
		Depth:                  r.Enumerated(2, false) == 1,
		Altitude:               int(r.Constrained(0, 32767)),
		UncertaintySemiMajor:   int(r.Constrained(0, 127)),
		UncertaintySemiMinor:   int(r.Constrained(0, 127)),
		OrientationOfMajorAxis: int(r.Constrained(0, 179)),
		UncertaintyAltitude:    int(r.Constrained(0, 127)),
		Confidence:             int(r.Constrained(0, 100)),
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return a
}

// CellMeasurement is one cell of a RSRP or RSRQ result list.
type CellMeasurement struct {
	PCI   int
	ARFCN int
	CGI   *CGI
	// Value is the cell level report value (TS 38.133 clauses 10.1.6 and
	// 10.1.11 for NR, TS 36.133 for E-UTRA), nil when not given.
	Value *int
	// PerBeam are the per SSB or per CSI-RS values: beam index to value.
	PerBeam map[int]int
}

// MeasuredResult is one MeasuredResultsValue (clause 9.2.7).
type MeasuredResult struct {
	Quantity MeasurementQuantity
	// Value holds AoA, timing advance and NR-TADV results.
	Value int
	// Cells holds RSRP and RSRQ results.
	Cells []CellMeasurement
	// Raw is the encoding of an NR result the LMF does not decode (UL-AoA,
	// UE Rx-Tx time difference) or of an unknown extension.
	Raw   []byte
	RawID int
}

// ECIDResult is an E-CID-MeasurementResult (clause 9.2.7).
type ECIDResult struct {
	ServingCell CGI
	TAC         [3]byte
	AccessPoint *AccessPointPosition
	Measured    []MeasuredResult
}

func readECIDResult(r *aper.Reader) ECIDResult {
	ext := r.Bit()
	hasAP, hasMeasured, hasExt := r.Bit(), r.Bit(), r.Bit()
	var res ECIDResult
	res.ServingCell = readNgRanCGI(r)
	copy(res.TAC[:], r.OctetString(3, 3))
	if hasAP {
		ap := readAccessPointPosition(r)
		res.AccessPoint = &ap
	}
	if hasMeasured {
		n := r.Length(1, maxNoMeas)
		for range n {
			res.Measured = append(res.Measured, readMeasuredResult(r))
			if r.Err() != nil {
				return res
			}
		}
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return res
}

func readMeasuredResult(r *aper.Reader) MeasuredResult {
	switch r.Constrained(0, 5) {
	case 0:
		return MeasuredResult{Quantity: QuantityAngleOfArrival, Value: int(r.Constrained(0, 719))}
	case 1:
		return MeasuredResult{Quantity: QuantityTimingAdvanceType1, Value: int(r.Constrained(0, 7690))}
	case 2:
		return MeasuredResult{Quantity: QuantityTimingAdvanceType2, Value: int(r.Constrained(0, 7690))}
	case 3:
		return MeasuredResult{Quantity: QuantityRSRP, Cells: readEUTRAList(r, 97)}
	case 4:
		return MeasuredResult{Quantity: QuantityRSRQ, Cells: readEUTRAList(r, 34)}
	}
	// choice-Extension: ProtocolIE-Single-Container with the NR results.
	field := readField(r)
	m := MeasuredResult{RawID: field.ID}
	er := aper.NewReader(field.Value)
	switch field.ID {
	case IDResultSSRSRP:
		m.Quantity, m.Cells = QuantitySSRSRP, readNRList(er, false)
	case IDResultSSRSRQ:
		m.Quantity, m.Cells = QuantitySSRSRQ, readNRList(er, false)
	case IDResultCSIRSRP:
		m.Quantity, m.Cells = QuantityCSIRSRP, readNRList(er, true)
	case IDResultCSIRSRQ:
		m.Quantity, m.Cells = QuantityCSIRSRQ, readNRList(er, true)
	case IDNRTADV:
		m.Quantity, m.Value = QuantityTimingAdvanceNR, int(er.Constrained(0, 7690))
	case IDAngleOfArrivalNR:
		m.Quantity, m.Raw = QuantityAngleOfArrivalNR, field.Value
		return m
	case IDUERxTxTimeDiff:
		m.Quantity, m.Raw = QuantityUERxTxTimeDiff, field.Value
		return m
	default:
		m.Quantity, m.Raw = -1, field.Value
		return m
	}
	if err := er.Err(); err != nil {
		// The extension is an open type: a bad one only loses itself.
		m.Cells, m.Raw = nil, field.Value
	}
	return m
}

// readNRList reads ResultSS-RSRP, ResultSS-RSRQ, ResultCSI-RSRP or
// ResultCSI-RSRQ (clause 9.2.37): all have the same structure; CSI-RS
// indexes run 0..95, SSB indexes 0..63.
func readNRList(r *aper.Reader, csi bool) []CellMeasurement {
	n := r.Length(1, maxCellReportNR)
	cells := make([]CellMeasurement, 0, n)
	for range n {
		ext := r.Bit()
		hasCGI, hasValue, hasBeams, hasExt := r.Bit(), r.Bit(), r.Bit(), r.Bit()
		c := CellMeasurement{PCI: int(r.Constrained(0, 1007)), ARFCN: int(r.Constrained(0, 3279165))}
		if hasCGI {
			cgi := readCGINR(r)
			c.CGI = &cgi
		}
		if hasValue {
			v := int(r.Constrained(0, 127))
			c.Value = &v
		}
		if hasBeams {
			c.PerBeam = map[int]int{}
			maxIndex := int64(63)
			if csi {
				maxIndex = 95
			}
			beams := r.Length(1, maxIndexes)
			for range beams {
				itemExt := r.Bit()
				itemHasExt := r.Bit()
				index := int(r.Constrained(0, maxIndex))
				c.PerBeam[index] = int(r.Constrained(0, 127))
				if itemHasExt {
					readExtensionContainer(r)
				}
				r.SkipExtensions(itemExt)
			}
		}
		if hasExt {
			readExtensionContainer(r)
		}
		r.SkipExtensions(ext)
		cells = append(cells, c)
		if r.Err() != nil {
			break
		}
	}
	return cells
}

// readEUTRAList reads ResultRSRP-EUTRA or ResultRSRQ-EUTRA; valueMax is 97
// for RSRP and 34 for RSRQ.
func readEUTRAList(r *aper.Reader, valueMax int64) []CellMeasurement {
	n := r.Length(1, maxCellReport)
	cells := make([]CellMeasurement, 0, n)
	for range n {
		ext := r.Bit()
		hasCGI, hasExt := r.Bit(), r.Bit()
		c := CellMeasurement{PCI: int(r.ExtConstrained(0, 503)), ARFCN: int(r.ExtConstrained(0, 262143))}
		if hasCGI {
			cgi := readCGIEUTRA(r)
			c.CGI = &cgi
		}
		v := int(r.ExtConstrained(0, valueMax))
		c.Value = &v
		if hasExt {
			readExtensionContainer(r)
		}
		r.SkipExtensions(ext)
		cells = append(cells, c)
		if r.Err() != nil {
			break
		}
	}
	return cells
}

// ECIDInitiationResponse is an E-CID MEASUREMENT INITIATION RESPONSE
// (clause 9.1.1.2).
type ECIDInitiationResponse struct {
	TransactionID    int
	LMFMeasurementID int
	RANMeasurementID int
	Result           *ECIDResult // on demand answers carry the result
	CellPortionID    *int
}

// ECIDInitiationFailure is an E-CID MEASUREMENT INITIATION FAILURE (clause
// 9.1.1.3).
type ECIDInitiationFailure struct {
	TransactionID    int
	LMFMeasurementID int
	Cause            Cause
}

// ECIDFailureIndication is an E-CID MEASUREMENT FAILURE INDICATION (clause
// 9.1.1.4): periodic reporting stopped.
type ECIDFailureIndication struct {
	TransactionID    int
	LMFMeasurementID int
	RANMeasurementID int
	Cause            Cause
}

// ECIDReport is an E-CID MEASUREMENT REPORT (clause 9.1.1.5).
type ECIDReport struct {
	TransactionID    int
	LMFMeasurementID int
	RANMeasurementID int
	Result           ECIDResult
	CellPortionID    *int
}

// ErrorIndication is an ERROR INDICATION (clause 9.1.3.1).
type ErrorIndication struct {
	TransactionID int
	Cause         *Cause
	// Diagnostics, when set, is sent as the Criticality Diagnostics IE.
	Diagnostics *CriticalityDiagnostics
}

// CriticalityDiagnostics identifies the message and IEs an error is about
// (clause 9.2.2).
type CriticalityDiagnostics struct {
	ProcedureCode        int
	TriggeringMessage    PDUType
	ProcedureCriticality Criticality
	TransactionID        int
	IEs                  []IEDiagnostic
}

// DiagnosticsFor fills the diagnostics of a received PDU.
func DiagnosticsFor(p *PDU, ies []IEDiagnostic) *CriticalityDiagnostics {
	return &CriticalityDiagnostics{
		ProcedureCode: p.ProcedureCode, TriggeringMessage: p.Type, ProcedureCriticality: p.Criticality,
		TransactionID: p.TransactionID, IEs: ies,
	}
}

func writeCriticalityDiagnostics(w *aper.Writer, c *CriticalityDiagnostics) {
	w.Bit(false)
	// procedureCode, triggeringMessage, procedureCriticality,
	// nrppatransactionID, iEsCriticalityDiagnostics, iE-Extensions.
	w.Bits(0xf, 4)
	w.Bit(len(c.IEs) > 0)
	w.Bit(false)
	w.Constrained(int64(c.ProcedureCode), 0, 255)
	w.Enumerated(int(c.TriggeringMessage), 3, false)
	w.Enumerated(int(c.ProcedureCriticality), 3, false)
	w.Constrained(int64(c.TransactionID), 0, MaxTransactionID)
	if len(c.IEs) == 0 {
		return
	}
	w.Length(len(c.IEs), 1, 256)
	for _, ie := range c.IEs {
		w.Bit(false)
		w.Bit(false)
		w.Enumerated(int(ie.Criticality), 3, false)
		w.Constrained(int64(ie.ID), 0, protocolIEIDBits)
		typeOfError := 0
		if ie.Missing {
			typeOfError = 1
		}
		w.Enumerated(typeOfError, 2, true)
	}
}

// Encode returns the NRPPa PDU.
func (m *ErrorIndication) Encode() ([]byte, error) {
	var ies []IE
	if m.Cause != nil {
		ie, err := newIE(IDCause, Ignore, func(w *aper.Writer) { writeCause(w, *m.Cause) })
		if err != nil {
			return nil, err
		}
		ies = append(ies, ie)
	}
	if m.Diagnostics != nil {
		ie, err := newIE(IDCriticalityDiagnostics, Ignore, func(w *aper.Writer) { writeCriticalityDiagnostics(w, m.Diagnostics) })
		if err != nil {
			return nil, err
		}
		ies = append(ies, ie)
	}
	p := &PDU{Type: InitiatingMessage, ProcedureCode: ProcErrorIndication, Criticality: Ignore, TransactionID: m.TransactionID, IEs: ies}
	return p.Encode()
}

// ErrUnsupported is returned by Parse for procedures the LMF does not run.
var ErrUnsupported = errors.New("nrppa: procedure not supported")

// Parse decodes the message of a PDU into one of the message types of this
// package. Errors that are IEError values name the IEs at fault.
func Parse(p *PDU) (any, error) {
	m, _, err := ParseWithDiagnostics(p)
	return m, err
}

// ParseWithDiagnostics is Parse that also returns the IEs with criticality
// notify that were not understood, which the receiver reports in an ERROR
// INDICATION (TS 38.413 clause 10.3.4.2, applied by TS 38.455 clause 10).
func ParseWithDiagnostics(p *PDU) (any, []IEDiagnostic, error) {
	d := newIEReader(p)
	var m any
	switch {
	case p.Type == SuccessfulOutcome && p.ProcedureCode == ProcECIDMeasurementInitiation:
		v := &ECIDInitiationResponse{TransactionID: p.TransactionID}
		d.mandatory(IDLMFUEMeasurementID, func(r *aper.Reader) { v.LMFMeasurementID = readMeasID(r) })
		d.mandatory(IDRANUEMeasurementID, func(r *aper.Reader) { v.RANMeasurementID = readMeasID(r) })
		var res ECIDResult
		if d.optional(IDECIDMeasurementResult, func(r *aper.Reader) { res = readECIDResult(r) }) {
			v.Result = &res
		}
		v.CellPortionID = cellPortion(d)
		d.optional(IDCriticalityDiagnostics, readCriticalityDiagnostics)
		d.find(IDOtherRATMeasurementResult)
		d.find(IDWLANMeasurementResult)
		m = v
	case p.Type == UnsuccessfulOutcome && p.ProcedureCode == ProcECIDMeasurementInitiation:
		v := &ECIDInitiationFailure{TransactionID: p.TransactionID}
		d.mandatory(IDLMFUEMeasurementID, func(r *aper.Reader) { v.LMFMeasurementID = readMeasID(r) })
		d.mandatory(IDCause, func(r *aper.Reader) { v.Cause = readCause(r) })
		d.optional(IDCriticalityDiagnostics, readCriticalityDiagnostics)
		m = v
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcECIDMeasurementFailureInd:
		v := &ECIDFailureIndication{TransactionID: p.TransactionID}
		d.mandatory(IDLMFUEMeasurementID, func(r *aper.Reader) { v.LMFMeasurementID = readMeasID(r) })
		d.mandatory(IDRANUEMeasurementID, func(r *aper.Reader) { v.RANMeasurementID = readMeasID(r) })
		d.mandatory(IDCause, func(r *aper.Reader) { v.Cause = readCause(r) })
		m = v
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcECIDMeasurementReport:
		v := &ECIDReport{TransactionID: p.TransactionID}
		d.mandatory(IDLMFUEMeasurementID, func(r *aper.Reader) { v.LMFMeasurementID = readMeasID(r) })
		d.mandatory(IDRANUEMeasurementID, func(r *aper.Reader) { v.RANMeasurementID = readMeasID(r) })
		d.mandatory(IDECIDMeasurementResult, func(r *aper.Reader) { v.Result = readECIDResult(r) })
		v.CellPortionID = cellPortion(d)
		m = v
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcECIDMeasurementInitiation:
		v := &ECIDInitiationRequest{TransactionID: p.TransactionID}
		var report int
		d.mandatory(IDLMFUEMeasurementID, func(r *aper.Reader) { v.LMFMeasurementID = readMeasID(r) })
		d.mandatory(IDReportCharacteristics, func(r *aper.Reader) { report = r.Enumerated(2, true) })
		v.Periodic = report == reportPeriodic
		if v.Periodic {
			d.mandatory(IDMeasurementPeriodicity, func(r *aper.Reader) { v.Periodicity = r.Enumerated(periodicityRoots, true) })
		}
		d.mandatory(IDMeasurementQuantities, func(r *aper.Reader) { v.Quantities = readQuantities(r) })
		d.find(IDOtherRATMeasurementQuantities)
		d.find(IDWLANMeasurementQuantities)
		d.find(IDMeasurementPeriodicityNRAoA)
		m = v
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcECIDMeasurementTermination:
		v := &ECIDTermination{TransactionID: p.TransactionID}
		d.mandatory(IDLMFUEMeasurementID, func(r *aper.Reader) { v.LMFMeasurementID = readMeasID(r) })
		d.mandatory(IDRANUEMeasurementID, func(r *aper.Reader) { v.RANMeasurementID = readMeasID(r) })
		m = v
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcErrorIndication:
		v := &ErrorIndication{TransactionID: p.TransactionID}
		var c Cause
		if d.optional(IDCause, func(r *aper.Reader) { c = readCause(r) }) {
			v.Cause = &c
		}
		d.optional(IDCriticalityDiagnostics, readCriticalityDiagnostics)
		m = v
	default:
		v, ok := parseUplink(p, d)
		if !ok {
			return nil, nil, fmt.Errorf("%w: %s procedure %d", ErrUnsupported, p.Type, p.ProcedureCode)
		}
		m = v
	}
	err := d.done()
	return m, d.notify, err
}

func readQuantities(r *aper.Reader) []MeasurementQuantity {
	n := r.Length(1, maxNoMeas)
	out := make([]MeasurementQuantity, 0, n)
	for range n {
		field := readField(r)
		if field.ID != IDMeasurementQuantitiesItem {
			r.Fail(fmt.Errorf("nrppa: measurement quantities item with IE %d", field.ID))
			return nil
		}
		ir := aper.NewReader(field.Value)
		ext := ir.Bit()
		hasExt := ir.Bit()
		q := MeasurementQuantity(ir.Enumerated(quantityRoots, true))
		if hasExt {
			readExtensionContainer(ir)
		}
		ir.SkipExtensions(ext)
		if err := ir.Err(); err != nil {
			r.Fail(err)
			return nil
		}
		out = append(out, q)
	}
	return out
}

func cellPortion(d *ieReader) *int {
	var v int
	if d.optional(IDCellPortionID, func(r *aper.Reader) { v = int(r.ExtConstrained(0, 4095)) }) {
		return &v
	}
	return nil
}
