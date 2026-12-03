// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nrppa encodes and decodes the NRPPa messages the LMF uses (TS
// 38.455 Rel-18, ASN.1 of clause 9.3). A PDU is first read into its
// protocol IEs as raw open types; each message type then decodes the IEs it
// knows. IEs it does not know are kept and handled by their criticality
// (clause 10.3.4.1), so a newer gNB does not break the LMF.
package nrppa

import (
	"errors"
	"fmt"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/aper"
)

// PDU types of NRPPA-PDU (clause 9.3.2).
type PDUType int

const (
	InitiatingMessage PDUType = iota
	SuccessfulOutcome
	UnsuccessfulOutcome
)

func (t PDUType) String() string {
	switch t {
	case InitiatingMessage:
		return "initiatingMessage"
	case SuccessfulOutcome:
		return "successfulOutcome"
	case UnsuccessfulOutcome:
		return "unsuccessfulOutcome"
	}
	return fmt.Sprintf("PDUType(%d)", int(t))
}

// Criticality (clause 9.3.5).
type Criticality int

const (
	Reject Criticality = iota
	Ignore
	Notify
)

// Procedure codes (clause 9.3.7).
const (
	ProcErrorIndication            = 0
	ProcPrivateMessage             = 1
	ProcECIDMeasurementInitiation  = 2
	ProcECIDMeasurementFailureInd  = 3
	ProcECIDMeasurementReport      = 4
	ProcECIDMeasurementTermination = 5
	ProcPositioningInformationExch = 9
	ProcMeasurement                = 11
	ProcTRPInformationExchange     = 16
	ProcPositioningActivation      = 17
	ProcPositioningDeactivation    = 18
	MaxTransactionID               = 32767
	maxProtocolIEs                 = 65535
	maxProtocolExtensions          = 65535
	protocolIEIDBits               = 65535
)

// Protocol IE IDs (clause 9.3.7).
const (
	IDCause                          = 0
	IDCriticalityDiagnostics         = 1
	IDLMFUEMeasurementID             = 2
	IDReportCharacteristics          = 3
	IDMeasurementPeriodicity         = 4
	IDMeasurementQuantities          = 5
	IDRANUEMeasurementID             = 6
	IDECIDMeasurementResult          = 7
	IDMeasurementQuantitiesItem      = 11
	IDCellPortionID                  = 14
	IDOtherRATMeasurementQuantities  = 15
	IDOtherRATMeasurementResult      = 17
	IDWLANMeasurementQuantities      = 19
	IDWLANMeasurementResult          = 21
	IDResultSSRSRP                   = 32
	IDResultSSRSRQ                   = 33
	IDResultCSIRSRP                  = 34
	IDResultCSIRSRQ                  = 35
	IDAngleOfArrivalNR               = 36
	IDGeographicalCoordinates        = 37
	IDNRTADV                         = 94
	IDMeasurementPeriodicityNRAoA    = 105
	IDUERxTxTimeDiff                 = 118
	IDMeasuredResultsAssociatedInfos = 153
)

// IE is one protocol IE: its ID, criticality and the encoding of its value.
type IE struct {
	ID          int
	Criticality Criticality
	Value       []byte
}

// PDU is an NRPPa PDU whose message is a protocol IE container, which holds
// for every procedure the LMF runs.
type PDU struct {
	Type          PDUType
	ProcedureCode int
	Criticality   Criticality
	TransactionID int
	IEs           []IE
}

// ErrNotContainer is returned for a message that is not a protocol IE
// container (the private message).
var ErrNotContainer = errors.New("nrppa: message is not a protocol IE container")

// Encode returns the APER encoding of the PDU.
func (p *PDU) Encode() ([]byte, error) {
	if p.TransactionID < 0 || p.TransactionID > MaxTransactionID {
		return nil, fmt.Errorf("nrppa: transaction ID %d out of range", p.TransactionID)
	}
	message, err := aper.Encode(func(w *aper.Writer) {
		w.Bit(false) // no extension additions
		writeContainer(w, p.IEs)
	})
	if err != nil {
		return nil, err
	}
	return aper.Encode(func(w *aper.Writer) {
		w.Bit(false) // NRPPA-PDU root alternative
		w.Constrained(int64(p.Type), 0, 2)
		w.Constrained(int64(p.ProcedureCode), 0, 255)
		w.Enumerated(int(p.Criticality), 3, false)
		w.Constrained(int64(p.TransactionID), 0, MaxTransactionID)
		w.OpenType(message)
	})
}

// Decode reads an NRPPa PDU.
func Decode(b []byte) (*PDU, error) {
	r := aper.NewReader(b)
	if r.Bit() {
		return nil, errors.New("nrppa: PDU type is an unknown extension")
	}
	p := &PDU{Type: PDUType(r.Constrained(0, 2))}
	p.ProcedureCode = int(r.Constrained(0, 255))
	p.Criticality = Criticality(r.Enumerated(3, false))
	p.TransactionID = int(r.Constrained(0, MaxTransactionID))
	message := r.OpenType()
	if err := r.Err(); err != nil {
		return nil, fmt.Errorf("nrppa: PDU header: %w", err)
	}
	if p.ProcedureCode == ProcPrivateMessage {
		return p, ErrNotContainer
	}
	mr := aper.NewReader(message)
	extended := mr.Bit()
	p.IEs = readContainer(mr)
	mr.SkipExtensions(extended)
	if err := mr.Err(); err != nil {
		return nil, fmt.Errorf("nrppa: protocol IEs: %w", err)
	}
	return p, nil
}

func writeContainer(w *aper.Writer, ies []IE) {
	w.Length(len(ies), 0, maxProtocolIEs)
	for _, ie := range ies {
		writeField(w, ie)
	}
}

// writeField writes a ProtocolIE-Field or ProtocolExtensionField.
func writeField(w *aper.Writer, ie IE) {
	w.Constrained(int64(ie.ID), 0, protocolIEIDBits)
	w.Enumerated(int(ie.Criticality), 3, false)
	w.OpenType(ie.Value)
}

func readContainer(r *aper.Reader) []IE {
	n := r.Length(0, maxProtocolIEs)
	ies := make([]IE, 0, n)
	for range n {
		ies = append(ies, readField(r))
		if r.Err() != nil {
			return nil
		}
	}
	return ies
}

func readField(r *aper.Reader) IE {
	return IE{
		ID:          int(r.Constrained(0, protocolIEIDBits)),
		Criticality: Criticality(r.Enumerated(3, false)),
		Value:       r.OpenType(),
	}
}

// readExtensionContainer reads past a ProtocolExtensionContainer: the LMF
// uses none of the extensions it may carry (all have criticality ignore).
func readExtensionContainer(r *aper.Reader) {
	n := r.Length(1, maxProtocolExtensions)
	for range n {
		readField(r)
		if r.Err() != nil {
			return
		}
	}
}

// newIE encodes an IE value.
func newIE(id int, criticality Criticality, f func(*aper.Writer)) (IE, error) {
	value, err := aper.Encode(f)
	return IE{ID: id, Criticality: criticality, Value: value}, err
}

// IEError is a protocol IE that cannot be understood (TS 38.455 clause
// 10.3): an unknown or undecodable IE with criticality reject, or a missing
// mandatory IE.
type IEError struct {
	ID          int
	Criticality Criticality
	Missing     bool
	Err         error
}

func (e *IEError) Error() string {
	if e.Missing {
		return fmt.Sprintf("nrppa: mandatory IE %d missing", e.ID)
	}
	return fmt.Sprintf("nrppa: IE %d not understood: %v", e.ID, e.Err)
}

func (e *IEError) Unwrap() error { return e.Err }

// ieReader decodes the IEs of a message and applies clause 10.3.4.1 to the
// IEs nobody asked for: an unknown IE with criticality reject makes the
// message fail, ignore and notify are skipped.
type ieReader struct {
	ies    []IE
	used   map[int]bool
	errs   []error
	notify []IEDiagnostic
}

// IEDiagnostic names an IE for the Criticality Diagnostics IE (clause
// 9.2.2): one not understood or missing.
type IEDiagnostic struct {
	Criticality Criticality
	ID          int
	Missing     bool // typeOfError missing, else not-understood
}

func newIEReader(p *PDU) *ieReader { return &ieReader{ies: p.IEs, used: map[int]bool{}} }

func (d *ieReader) find(id int) *IE {
	for i := range d.ies {
		if d.ies[i].ID == id {
			d.used[id] = true
			return &d.ies[i]
		}
	}
	return nil
}

// mandatory decodes a mandatory IE with f.
func (d *ieReader) mandatory(id int, f func(*aper.Reader)) {
	ie := d.find(id)
	if ie == nil {
		d.errs = append(d.errs, &IEError{ID: id, Missing: true})
		return
	}
	if !d.decode(ie, f) && ie.Criticality != Reject {
		// A mandatory IE that cannot be decoded leaves the message unusable.
		d.errs = append(d.errs, &IEError{ID: ie.ID, Criticality: ie.Criticality, Err: errors.New("undecodable")})
	}
}

// optional decodes an optional IE with f and reports whether it was there.
func (d *ieReader) optional(id int, f func(*aper.Reader)) bool {
	ie := d.find(id)
	if ie == nil {
		return false
	}
	return d.decode(ie, f)
}

func (d *ieReader) decode(ie *IE, f func(*aper.Reader)) bool {
	r := aper.NewReader(ie.Value)
	f(r)
	if err := r.Err(); err != nil {
		switch ie.Criticality {
		case Reject:
			d.errs = append(d.errs, &IEError{ID: ie.ID, Criticality: ie.Criticality, Err: err})
		case Notify:
			d.notify = append(d.notify, IEDiagnostic{Criticality: Notify, ID: ie.ID})
		}
		return false
	}
	return true
}

// done returns the decoding errors, counting unknown IEs with criticality
// reject.
func (d *ieReader) done() error {
	for _, ie := range d.ies {
		if d.used[ie.ID] {
			continue
		}
		switch ie.Criticality {
		case Reject:
			d.errs = append(d.errs, &IEError{ID: ie.ID, Criticality: Reject, Err: errors.New("unknown IE")})
		case Notify:
			d.notify = append(d.notify, IEDiagnostic{Criticality: Notify, ID: ie.ID})
		}
	}
	return errors.Join(d.errs...)
}
