// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrppa

import (
	"errors"
	"fmt"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/aper"
)

// Messages of the uplink positioning procedures (TS 38.455 clauses 8.2.6,
// 8.2.8, 8.2.9, 8.2.10 and 8.5.1): positioning information exchange, TRP
// information exchange, positioning activation and deactivation, and
// measurement. They carry UL-TDOA and UL-AoA (TS 38.305 clauses 8.13 and
// 8.14).

// Protocol IE IDs of the uplink procedures (clause 9.3.7).
const (
	IDRequestedSRSTransmissionCharacteristics = 12
	IDSRSConfiguration                        = 26
	IDTRPInformationTypeListTRPReq            = 29
	IDTRPInformationListTRPResp               = 30
	IDMeasurementBeamInfoRequest              = 31
	IDLMFMeasurementID                        = 39
	IDRANMeasurementID                        = 40
	IDTRPMeasurementRequestList               = 41
	IDTRPMeasurementResponseList              = 42
	IDTRPMeasurementReportList                = 43
	IDSRSType                                 = 44
	IDActivationTime                          = 45
	IDTRPList                                 = 47
	IDSystemFrameNumber                       = 49
	IDSlotNumber                              = 50
	IDTRPMeasurementQuantities                = 52
	IDAbortTransmission                       = 53
	IDSFNInitialisationTime                   = 54
	IDTRPInformationTypeItem                  = 57
	IDCellID                                  = 60
)

// Procedure codes of the measurement procedures (clause 9.3.7).
const (
	ProcMeasurementReport            = 12
	ProcMeasurementUpdate            = 13
	ProcMeasurementAbort             = 14
	ProcMeasurementFailureIndication = 15
)

// Limits (clause 9.3.8).
const (
	maxTRPs          = 65535
	maxTRPInfoTypes  = 64
	maxNoOfMeasTRPs  = 64
	maxNoPosMeas     = 16384
	maxNoPath        = 2
	maxMeasurementID = 65536
)

// MaxMeasurementID bounds the Measurement-ID of the measurement procedure
// (INTEGER (1..65536, ...)).
const MaxMeasurementID = maxMeasurementID

// ErrUnsupportedChoice is returned for a CHOICE alternative the LMF does not
// decode. Its encoding cannot be skipped, so the value is not usable.
var ErrUnsupportedChoice = errors.New("nrppa: CHOICE alternative not supported")

// TRPInformationType is a TRPInformationTypeItem (clause 9.1.1.14). The first
// eight are root values.
type TRPInformationType int

const (
	TRPInfoNRPCI TRPInformationType = iota
	TRPInfoNGRANCGI
	TRPInfoARFCN
	TRPInfoPRSConfig
	TRPInfoSSBInfo
	TRPInfoSFNInitTime
	TRPInfoSpatialDirectInfo
	TRPInfoGeoCoord
	trpInfoRoots = 8
)

// TRPInformationRequest is a TRP INFORMATION REQUEST (clause 9.1.1.14), non
// UE associated: the LMF asks a gNB for its TRPs.
type TRPInformationRequest struct {
	TransactionID int
	// TRPs limits the answer to these TRP IDs; empty asks for all.
	TRPs  []int
	Types []TRPInformationType
}

// Encode returns the NRPPa PDU.
func (m *TRPInformationRequest) Encode() ([]byte, error) {
	if len(m.Types) == 0 || len(m.Types) > maxTRPInfoTypes {
		return nil, fmt.Errorf("nrppa: %d TRP information types", len(m.Types))
	}
	b := ieBuilder{}
	if len(m.TRPs) > 0 {
		b.add(IDTRPList, Ignore, func(w *aper.Writer) {
			w.Length(len(m.TRPs), 1, maxTRPs)
			for _, id := range m.TRPs {
				w.Bit(false)
				w.Bit(false)
				writeTRPID(w, id)
			}
		})
	}
	b.add(IDTRPInformationTypeListTRPReq, Reject, func(w *aper.Writer) {
		w.Length(len(m.Types), 1, maxTRPInfoTypes)
		for _, t := range m.Types {
			item, err := aper.Encode(func(w *aper.Writer) { w.Enumerated(int(t), trpInfoRoots, true) })
			b.fail(err)
			writeField(w, IE{ID: IDTRPInformationTypeItem, Criticality: Reject, Value: item})
		}
	})
	return b.pdu(InitiatingMessage, ProcTRPInformationExchange, Reject, m.TransactionID)
}

// TRP is the information a gNB gave about one TRP (TRP Information IE).
type TRP struct {
	ID    int
	PCI   *int
	CGI   *CGI
	ARFCN *int
	// Position is the TRP antenna position when the gNB gave it directly.
	Position *TRPPosition
	// PRS is the DL-PRS configuration (clause 9.2.44), when given.
	PRS []PRSResourceSet
	// SFNInitialisationTime is the time of SFN 0 (clause 9.2.38, Relative
	// Time 1900: seconds since 1900-01-01 in 32.32 fixed point), when given.
	SFNInitialisationTime *uint64
}

// PRSResourceSet is a PRSResourceSet-Item (clause 9.2.44). Enumerations keep
// their index in the NRPPa list.
type PRSResourceSet struct {
	ID                int
	SubcarrierSpacing int // 0 kHz15, 1 kHz30, 2 kHz60, 3 kHz120
	Bandwidth         int // 1..63, in units of 4 PRBs from 24 (TS 38.331)
	StartPRB          int
	PointA            int // NR-ARFCN
	CombSize          int // 0 n2, 1 n4, 2 n6, 3 n12
	ExtendedCP        bool
	Periodicity       int // root index 0..19 (n4 .. n81920), 20.. the extensions n128, n256, n512
	SlotOffset        int
	Repetition        int // 0 rf1 .. 6 rf32
	TimeGap           int // 0 tg1 .. 5 tg32
	Symbols           int // 0 n2, 1 n4, 2 n6, 3 n12, 4 n1
	Muted             bool
	TransmitPower     int // dBm
	Resources         []PRSResource
}

// PRSResource is a PRSResource-Item (clause 9.2.44).
type PRSResource struct {
	ID           int
	SequenceID   int
	REOffset     int
	SlotOffset   int
	SymbolOffset int
}

// prsPeriods are the slot counts of resourceSetPeriodicity, root values
// then extensions.
var prsPeriods = [...]int{4, 5, 8, 10, 16, 20, 32, 40, 64, 80, 160, 320, 640, 1280, 2560, 5120, 10240, 20480, 40960, 81920, 128, 256, 512}

// PeriodSlots returns the periodicity in slots, or 0 if unknown.
func (s PRSResourceSet) PeriodSlots() int {
	if s.Periodicity < 0 || s.Periodicity >= len(prsPeriods) {
		return 0
	}
	return prsPeriods[s.Periodicity]
}

// TRPPosition is a TRP position given directly: the
// NG-RANAccessPointPosition or the high accuracy form.
type TRPPosition struct {
	Latitude, Longitude float64 // degrees
	Altitude            float64 // metres
	// Uncertainty is the horizontal semi-major uncertainty in metres.
	Uncertainty float64
}

// TRPInformationResponse is a TRP INFORMATION RESPONSE (clause 9.1.1.15).
type TRPInformationResponse struct {
	TransactionID int
	TRPs          []TRP
}

// TRPInformationFailure is a TRP INFORMATION FAILURE (clause 9.1.1.16).
type TRPInformationFailure struct {
	TransactionID int
	Cause         Cause
}

// PositioningInformationRequest is a POSITIONING INFORMATION REQUEST
// (clause 9.1.1.10), UE associated: the LMF asks the serving gNB for the
// UE's SRS configuration. The LMF sends no optional IE.
type PositioningInformationRequest struct {
	TransactionID int
}

// Encode returns the NRPPa PDU.
func (m *PositioningInformationRequest) Encode() ([]byte, error) {
	p := &PDU{Type: InitiatingMessage, ProcedureCode: ProcPositioningInformationExch, Criticality: Reject, TransactionID: m.TransactionID}
	return p.Encode()
}

// PositioningInformationResponse is a POSITIONING INFORMATION RESPONSE
// (clause 9.1.1.11). The SRS configuration and SFN initialisation time are
// kept as their encodings: the LMF passes them on in the MEASUREMENT
// REQUEST unchanged.
type PositioningInformationResponse struct {
	TransactionID     int
	SRSConfiguration  []byte
	SFNInitialisation []byte
}

// PositioningInformationFailure is a POSITIONING INFORMATION FAILURE
// (clause 9.1.1.12).
type PositioningInformationFailure struct {
	TransactionID int
	Cause         Cause
}

// SRSType selects the SRS to activate (clause 9.1.1.17).
type SRSType struct {
	// Aperiodic activates aperiodic SRS; else semi-persistent SRS of
	// ResourceSetID.
	Aperiodic     bool
	ResourceSetID int // 0..15
}

// PositioningActivationRequest is a POSITIONING ACTIVATION REQUEST (clause
// 9.1.1.17), UE associated.
type PositioningActivationRequest struct {
	TransactionID int
	SRS           SRSType
}

// Encode returns the NRPPa PDU.
func (m *PositioningActivationRequest) Encode() ([]byte, error) {
	b := ieBuilder{}
	b.add(IDSRSType, Reject, func(w *aper.Writer) {
		if m.SRS.Aperiodic {
			w.Constrained(1, 0, 2)
			w.Bit(false)
			w.Bits(0, 2) // no sRSResourceTrigger, no iE-Extensions
			w.Enumerated(0, 1, true)
			return
		}
		w.Constrained(0, 0, 2)
		w.Bit(false)
		w.Bit(false)
		w.ExtConstrained(int64(m.SRS.ResourceSetID), 0, 15)
	})
	return b.pdu(InitiatingMessage, ProcPositioningActivation, Reject, m.TransactionID)
}

// PositioningActivationResponse is a POSITIONING ACTIVATION RESPONSE
// (clause 9.1.1.18).
type PositioningActivationResponse struct {
	TransactionID int
}

// PositioningActivationFailure is a POSITIONING ACTIVATION FAILURE (clause
// 9.1.1.19).
type PositioningActivationFailure struct {
	TransactionID int
	Cause         Cause
}

// PositioningDeactivation is a POSITIONING DEACTIVATION (clause 9.1.1.20),
// UE associated.
type PositioningDeactivation struct {
	TransactionID int
	// ReleaseAll stops all SRS, else only ResourceSetID.
	ReleaseAll    bool
	ResourceSetID int
}

// Encode returns the NRPPa PDU.
func (m *PositioningDeactivation) Encode() ([]byte, error) {
	b := ieBuilder{}
	b.add(IDAbortTransmission, Ignore, func(w *aper.Writer) {
		if m.ReleaseAll {
			w.Constrained(1, 0, 2)
			return
		}
		w.Constrained(0, 0, 2)
		w.ExtConstrained(int64(m.ResourceSetID), 0, 15)
	})
	return b.pdu(InitiatingMessage, ProcPositioningDeactivation, Ignore, m.TransactionID)
}

// TRPMeasurementType is a TRPMeasurementType of the TRP Measurement
// Quantities IE.
type TRPMeasurementType int

const (
	MeasGNBRxTxTimeDiff TRPMeasurementType = iota
	MeasULSRSRSRP
	MeasULAoA
	MeasULRTOA
	measTypeRoots = 4
)

// TRPMeasurementQuantity is one TRPMeasurementQuantitiesList-Item.
type TRPMeasurementQuantity struct {
	Type TRPMeasurementType
	// Granularity is the timingReportingGranularityFactor k (0..5), the
	// reporting step 2^k Tc of timing results. Nil leaves it to the gNB.
	Granularity *int
}

// MeasurementRequest is a MEASUREMENT REQUEST (clause 9.1.4.1),
// non UE associated: the LMF asks a gNB to measure the UE's SRS at its
// TRPs.
type MeasurementRequest struct {
	TransactionID    int
	LMFMeasurementID int
	TRPs             []int
	Periodic         bool
	Periodicity      int
	Quantities       []TRPMeasurementQuantity
	// SFNInitialisation and SRSConfiguration are the encodings received in
	// the POSITIONING INFORMATION RESPONSE.
	SFNInitialisation []byte
	SRSConfiguration  []byte
}

// Encode returns the NRPPa PDU.
func (m *MeasurementRequest) Encode() ([]byte, error) {
	switch {
	case len(m.TRPs) == 0 || len(m.TRPs) > maxNoOfMeasTRPs:
		return nil, fmt.Errorf("nrppa: %d TRPs to measure", len(m.TRPs))
	case len(m.Quantities) == 0 || len(m.Quantities) > maxNoPosMeas:
		return nil, fmt.Errorf("nrppa: %d TRP measurement quantities", len(m.Quantities))
	}
	b := ieBuilder{}
	b.add(IDLMFMeasurementID, Reject, func(w *aper.Writer) { writeMeasurementID(w, m.LMFMeasurementID) })
	b.add(IDTRPMeasurementRequestList, Reject, func(w *aper.Writer) {
		w.Length(len(m.TRPs), 1, maxNoOfMeasTRPs)
		for _, id := range m.TRPs {
			w.Bit(false)
			w.Bits(0, 2) // no search window, no iE-extensions
			writeTRPID(w, id)
		}
	})
	report := reportOnDemand
	if m.Periodic {
		report = reportPeriodic
	}
	b.add(IDReportCharacteristics, Reject, func(w *aper.Writer) { w.Enumerated(report, 2, true) })
	if m.Periodic {
		b.add(IDMeasurementPeriodicity, Reject, func(w *aper.Writer) { w.Enumerated(m.Periodicity, periodicityRoots, true) })
	}
	b.add(IDTRPMeasurementQuantities, Reject, func(w *aper.Writer) {
		w.Length(len(m.Quantities), 1, maxNoPosMeas)
		for _, q := range m.Quantities {
			w.Bit(false)
			w.Bit(q.Granularity != nil)
			w.Bit(false)
			w.Enumerated(int(q.Type), measTypeRoots, true)
			if q.Granularity != nil {
				w.Constrained(int64(*q.Granularity), 0, 5)
			}
		}
	})
	if len(m.SFNInitialisation) > 0 {
		b.addRaw(IDSFNInitialisationTime, m.SFNInitialisation)
	}
	if len(m.SRSConfiguration) > 0 {
		b.addRaw(IDSRSConfiguration, m.SRSConfiguration)
	}
	return b.pdu(InitiatingMessage, ProcMeasurement, Reject, m.TransactionID)
}

// MeasurementResponse is a MEASUREMENT RESPONSE (clause 9.1.4.2); the
// MEASUREMENT REPORT (clause 9.1.4.4) of periodic measurements has the
// same content and is returned as this type with Report set.
type MeasurementResponse struct {
	TransactionID    int
	LMFMeasurementID int
	RANMeasurementID int
	TRPs             []TRPMeasurement
	Report           bool
}

// MeasurementFailure is a MEASUREMENT FAILURE (clause 9.1.4.3).
type MeasurementFailure struct {
	TransactionID    int
	LMFMeasurementID int
	Cause            Cause
}

// MeasurementFailureIndication is a MEASUREMENT FAILURE INDICATION (clause
// 9.1.4.7): periodic measurements stopped.
type MeasurementFailureIndication struct {
	TransactionID    int
	LMFMeasurementID int
	RANMeasurementID int
	Cause            Cause
}

// MeasurementAbort is a MEASUREMENT ABORT (clause 9.1.4.6).
type MeasurementAbort struct {
	TransactionID    int
	LMFMeasurementID int
	RANMeasurementID int
}

// Encode returns the NRPPa PDU.
func (m *MeasurementAbort) Encode() ([]byte, error) {
	b := ieBuilder{}
	b.add(IDLMFMeasurementID, Reject, func(w *aper.Writer) { writeMeasurementID(w, m.LMFMeasurementID) })
	b.add(IDRANMeasurementID, Reject, func(w *aper.Writer) { writeMeasurementID(w, m.RANMeasurementID) })
	return b.pdu(InitiatingMessage, ProcMeasurementAbort, Ignore, m.TransactionID)
}

// TRPMeasurement is one TRP-MeasurementResponseItem (clause 9.2.37).
type TRPMeasurement struct {
	TRPID   int
	Cell    *CGI // extension Cell-ID, when the gNB gives it
	Results []TRPResult
}

// TRPResult is one TrpMeasurementResultItem (clause 9.2.37).
type TRPResult struct {
	Type TRPMeasurementType
	// RTOA holds UL-RTOA and gNB Rx-Tx time difference results.
	RTOA *TimingReport
	// AoA holds an UL-AoA result.
	AoA *AngleOfArrival
	// RSRP is the UL-SRS-RSRP report value (0..126, TS 38.133).
	RSRP *int
	// RawID and Raw keep a result alternative of an extension the LMF does
	// not decode.
	RawID int
	Raw   []byte

	SFN  int
	Slot int
	// SCS is the subcarrier spacing of Slot in kHz.
	SCS int
	// Quality is the measurement quality when the gNB gave it.
	Quality *Quality
	// BeamSSB is the SSB index of the measurement beam, when given.
	BeamSSB *int
}

// TimingReport is a reported timing value: UL-RTOA (clause 9.2.39) or gNB
// Rx-Tx time difference (clause 9.2.40) with its reporting step k.
type TimingReport struct {
	K     int // reporting granularity: step 2^k Tc, 0..5
	Value int // report value
}

// AngleOfArrival is an UL-AoA (clause 9.2.38). Angles are TS 38.133 report
// values in 0.1 degree steps.
type AngleOfArrival struct {
	Azimuth int  // 0..3599
	Zenith  *int // 0..1799
	// LCS, when set, says the angles are in the local coordinate system
	// with this translation to the global one (clause 9.2.69).
	LCS *LCSToGCS
}

// LCSToGCS is an LCS-to-GCS-Translation (clause 9.2.69) in 0.1 degree steps.
type LCSToGCS struct {
	Alpha, Beta, Gamma int
}

// Quality is a TrpMeasurementQuality (clause 9.2.43).
type Quality struct {
	// Timing: Value in units of Resolution metres.
	Timing     bool
	Value      int
	Resolution float64 // metres for timing, degrees for angles
}

// Uncertainty returns the quality as metres (timing) or degrees (angle).
func (q Quality) Uncertainty() float64 { return float64(q.Value) * q.Resolution }

func writeTRPID(w *aper.Writer, id int) {
	if id < 1 || id > maxTRPs {
		w.Fail(fmt.Errorf("%w: TRP ID %d", aper.ErrRange, id))
		return
	}
	w.ExtConstrained(int64(id), 1, maxTRPs)
}

func readTRPID(r *aper.Reader) int { return int(r.ExtConstrained(1, maxTRPs)) }

func writeMeasurementID(w *aper.Writer, id int) {
	if id < 1 || id > maxMeasurementID {
		w.Fail(fmt.Errorf("%w: measurement ID %d", aper.ErrRange, id))
		return
	}
	w.ExtConstrained(int64(id), 1, maxMeasurementID)
}

func readMeasurementID(r *aper.Reader) int { return int(r.ExtConstrained(1, maxMeasurementID)) }

// ieBuilder collects the IEs of a message and the first encoding error.
type ieBuilder struct {
	ies []IE
	err error
}

func (b *ieBuilder) fail(err error) {
	if b.err == nil {
		b.err = err
	}
}

func (b *ieBuilder) add(id int, c Criticality, f func(*aper.Writer)) {
	ie, err := newIE(id, c, f)
	b.fail(err)
	b.ies = append(b.ies, ie)
}

// addRaw adds an IE from its encoding, with criticality ignore (all the
// IEs the LMF passes on unchanged have it).
func (b *ieBuilder) addRaw(id int, value []byte) {
	b.ies = append(b.ies, IE{ID: id, Criticality: Ignore, Value: value})
}

func (b *ieBuilder) pdu(t PDUType, code int, c Criticality, transactionID int) ([]byte, error) {
	if b.err != nil {
		return nil, b.err
	}
	p := &PDU{Type: t, ProcedureCode: code, Criticality: c, TransactionID: transactionID, IEs: b.ies}
	return p.Encode()
}

// readTRPInformationList reads a TRPInformationListTRPResp.
func readTRPInformationList(r *aper.Reader) []TRP {
	n := r.Length(1, maxTRPs)
	out := make([]TRP, 0, min(n, 64))
	for range n {
		ext := r.Bit()
		hasExt := r.Bit()
		out = append(out, readTRPInformation(r))
		if hasExt {
			readExtensionContainer(r)
		}
		r.SkipExtensions(ext)
		if r.Err() != nil {
			return nil
		}
	}
	return out
}

func readTRPInformation(r *aper.Reader) TRP {
	ext := r.Bit()
	hasExt := r.Bit()
	t := TRP{ID: readTRPID(r)}
	n := r.Length(1, maxTRPInfoTypes)
	for range n {
		switch r.Constrained(0, 8) {
		case 0:
			v := int(r.Constrained(0, 1007))
			t.PCI = &v
		case 1:
			c := readCGINR(r)
			t.CGI = &c
		case 2:
			v := int(r.Constrained(0, 3279165))
			t.ARFCN = &v
		case 3:
			t.PRS = readPRSConfiguration(r)
		case 4:
			skipSSBInfo(r)
		case 5:
			v := r.FixedBitString(64)
			t.SFNInitialisationTime = &v
		case 7:
			t.Position = readGeographicalCoordinates(r)
		case 8:
			readField(r)
		default:
			r.Fail(fmt.Errorf("%w: TRP information type", ErrUnsupportedChoice))
		}
		if r.Err() != nil {
			return t
		}
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return t
}

// Limits of the PRS and SSB information (clause 9.3.8).
const (
	maxPRSResourceSets = 8
	maxPRSResources    = 64
	maxSSBs            = 255
	prsPeriodRoots     = 20
)

// endSequence reads the optional iE-Extensions and the extension additions
// of a SEQUENCE.
func endSequence(r *aper.Reader, extended, hasExt bool) {
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(extended)
}

// readPRSConfiguration reads a PRSConfiguration (clause 9.2.44): the DL-PRS
// of the TRP, which the LMF passes to the UE as assistance data. A gNB can
// also send it unasked.
func readPRSConfiguration(r *aper.Reader) []PRSResourceSet {
	ext, hasExt := r.Bit(), r.Bit()
	n := r.Length(1, maxPRSResourceSets)
	out := make([]PRSResourceSet, 0, n)
	for range n {
		out = append(out, readPRSResourceSet(r))
		if r.Err() != nil {
			return nil
		}
	}
	endSequence(r, ext, hasExt)
	return out
}

func readPRSResourceSet(r *aper.Reader) PRSResourceSet {
	ext, hasMuting, hasExt := r.Bit(), r.Bit(), r.Bit()
	s := PRSResourceSet{
		ID:                int(r.Constrained(0, 7)),
		SubcarrierSpacing: r.Enumerated(4, true),
		Bandwidth:         int(r.Constrained(1, 63)),
		StartPRB:          int(r.Constrained(0, 2176)),
		PointA:            int(r.Constrained(0, 3279165)),
		CombSize:          r.Enumerated(4, true),
		ExtendedCP:        r.Enumerated(2, true) == 1,
		Periodicity:       r.Enumerated(prsPeriodRoots, true),
		SlotOffset:        int(r.ExtConstrained(0, 81919)),
		Repetition:        r.Enumerated(7, true),
		TimeGap:           r.Enumerated(6, true),
		Symbols:           r.Enumerated(4, true),
		Muted:             hasMuting,
	}
	if hasMuting {
		skipPRSMuting(r)
	}
	s.TransmitPower = int(r.Constrained(-60, 50))
	n := r.Length(1, maxPRSResources)
	for range n {
		s.Resources = append(s.Resources, readPRSResource(r))
		if r.Err() != nil {
			return s
		}
	}
	endSequence(r, ext, hasExt)
	return s
}

func skipPRSMuting(r *aper.Reader) {
	ext, hasOption1, hasOption2, hasExt := r.Bit(), r.Bit(), r.Bit(), r.Bit()
	if hasOption1 {
		optExt, optHasExt := r.Bit(), r.Bit()
		skipMutingPattern(r)
		r.Enumerated(4, true) // mutingBitRepetitionFactor
		endSequence(r, optExt, optHasExt)
	}
	if hasOption2 {
		optExt, optHasExt := r.Bit(), r.Bit()
		skipMutingPattern(r)
		endSequence(r, optExt, optHasExt)
	}
	endSequence(r, ext, hasExt)
}

func skipMutingPattern(r *aper.Reader) {
	sizes := [...]uint{2, 4, 6, 8, 16, 32}
	c := r.Constrained(0, 6)
	if c == 6 {
		readField(r)
		return
	}
	r.FixedBitString(sizes[c])
}

func readPRSResource(r *aper.Reader) PRSResource {
	ext, hasQCL, hasExt := r.Bit(), r.Bit(), r.Bit()
	p := PRSResource{
		ID:           int(r.Constrained(0, 63)),
		SequenceID:   int(r.Constrained(0, 4095)),
		REOffset:     int(r.ExtConstrained(0, 11)),
		SlotOffset:   int(r.Constrained(0, 511)),
		SymbolOffset: int(r.Constrained(0, 12)),
	}
	if hasQCL {
		switch r.Constrained(0, 2) {
		case 0: // qCLSourceSSB
			qext, hasIndex, qhasExt := r.Bit(), r.Bit(), r.Bit()
			r.Constrained(0, 1007)
			if hasIndex {
				r.Constrained(0, 63)
			}
			endSequence(r, qext, qhasExt)
		case 1: // qCLSourcePRS
			qext, hasID, qhasExt := r.Bit(), r.Bit(), r.Bit()
			r.Constrained(0, 7)
			if hasID {
				r.Constrained(0, 63)
			}
			endSequence(r, qext, qhasExt)
		default:
			readField(r)
		}
	}
	endSequence(r, ext, hasExt)
	return p
}

// skipSSBInfo reads past an SSBInfo (clause 9.2.46), for the same reason.
func skipSSBInfo(r *aper.Reader) {
	ext, hasExt := r.Bit(), r.Bit()
	n := r.Length(1, maxSSBs)
	for range n {
		itemExt, itemHasExt := r.Bit(), r.Bit()
		skipTFConfiguration(r)
		r.Constrained(0, 1007) // pCI-NR
		endSequence(r, itemExt, itemHasExt)
		if r.Err() != nil {
			return
		}
	}
	endSequence(r, ext, hasExt)
}

func skipTFConfiguration(r *aper.Reader) {
	ext, hasBurst, hasTime, hasExt := r.Bit(), r.Bit(), r.Bit(), r.Bit()
	r.Constrained(0, 3279165) // sSB-frequency
	r.Enumerated(4, true)     // sSB-subcarrier-spacing
	r.Constrained(-60, 50)    // sSB-Transmit-power
	r.Enumerated(6, true)     // sSB-periodicity
	r.Constrained(0, 1)       // sSB-half-frame-offset
	r.Constrained(0, 15)      // sSB-SFN-offset
	if hasBurst {
		switch r.Constrained(0, 3) {
		case 0:
			r.FixedBitString(4)
		case 1:
			r.FixedBitString(8)
		case 2:
			r.FixedBitString(64)
		default:
			readField(r)
		}
	}
	if hasTime {
		r.FixedBitString(64)
	}
	endSequence(r, ext, hasExt)
}

// readGeographicalCoordinates reads a GeographicalCoordinates with a
// direct TRP position. A referenced position or DL-PRS resource
// coordinates are not supported.
func readGeographicalCoordinates(r *aper.Reader) *TRPPosition {
	ext := r.Bit()
	hasPRS := r.Bit()
	hasExt := r.Bit()
	var pos *TRPPosition
	switch r.Constrained(0, 2) {
	case 0: // direct
		dext := r.Bit()
		dhasExt := r.Bit()
		switch r.Constrained(0, 2) {
		case 0:
			a := readAccessPointPosition(r)
			lat, lon := a.Degrees()
			pos = &TRPPosition{Latitude: lat, Longitude: lon, Altitude: a.AltitudeMetres(), Uncertainty: uncertaintyMetres(a.UncertaintySemiMajor)}
		case 1:
			pos = readHighAccuracyPosition(r)
		default:
			r.Fail(fmt.Errorf("%w: TRP position accuracy", ErrUnsupportedChoice))
			return nil
		}
		if dhasExt {
			readExtensionContainer(r)
		}
		r.SkipExtensions(dext)
	default:
		r.Fail(fmt.Errorf("%w: referenced TRP position", ErrUnsupportedChoice))
		return nil
	}
	if hasPRS {
		r.Fail(fmt.Errorf("%w: DL-PRS resource coordinates", ErrUnsupportedChoice))
		return nil
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return pos
}

// readHighAccuracyPosition reads an NGRANHighAccuracyAccessPointPosition
// (clause 9.2.49), coded as a TS 23.032 high accuracy point (clause 6.1a:
// 2^31 steps over 90 and 180 degrees) with altitude in 0.01 m (6.3a).
func readHighAccuracyPosition(r *aper.Reader) *TRPPosition {
	ext := r.Bit()
	hasExt := r.Bit()
	lat := r.Constrained(-2147483648, 2147483647)
	lon := r.Constrained(-2147483648, 2147483647)
	alt := r.Constrained(-64000, 1280000)
	semiMajor := r.Constrained(0, 255)
	r.Constrained(0, 255)
	r.Constrained(0, 179)
	r.Constrained(0, 100)
	r.Constrained(0, 255)
	r.Constrained(0, 100)
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return &TRPPosition{
		Latitude:  float64(lat) * 90 / (1 << 31),
		Longitude: float64(lon) * 180 / (1 << 31),
		Altitude:  float64(alt) / 100,
		// TS 23.032 clause 6.2a: r = 0.3((1+0.02)^k - 1).
		Uncertainty: highAccuracyUncertainty(int(semiMajor)),
	}
}

// uncertaintyMetres decodes a TS 23.032 uncertainty code (clause 6.2).
func uncertaintyMetres(k int) float64 { return 10 * (pow(1.1, k) - 1) }

func highAccuracyUncertainty(k int) float64 { return 0.3 * (pow(1.02, k) - 1) }

func pow(x float64, n int) float64 {
	v := 1.0
	for range n {
		v *= x
	}
	return v
}

// readTRPMeasurementList reads a TRP-MeasurementResponseList.
func readTRPMeasurementList(r *aper.Reader) []TRPMeasurement {
	n := r.Length(1, maxNoOfMeasTRPs)
	out := make([]TRPMeasurement, 0, n)
	for range n {
		ext := r.Bit()
		hasExt := r.Bit()
		m := TRPMeasurement{TRPID: readTRPID(r)}
		k := r.Length(1, maxNoPosMeas)
		for range k {
			m.Results = append(m.Results, readTRPResult(r))
			if r.Err() != nil {
				return nil
			}
		}
		if hasExt {
			for _, f := range readExtensionFields(r) {
				if f.ID == IDCellID {
					cr := aper.NewReader(f.Value)
					c := readCGINR(cr)
					if cr.Err() == nil {
						m.Cell = &c
					}
				}
			}
		}
		r.SkipExtensions(ext)
		if r.Err() != nil {
			return nil
		}
		out = append(out, m)
	}
	return out
}

// readExtensionFields reads a ProtocolExtensionContainer and returns its
// fields.
func readExtensionFields(r *aper.Reader) []IE {
	n := r.Length(1, maxProtocolExtensions)
	out := make([]IE, 0, n)
	for range n {
		out = append(out, readField(r))
		if r.Err() != nil {
			return nil
		}
	}
	return out
}

func readTRPResult(r *aper.Reader) TRPResult {
	ext := r.Bit()
	hasQuality := r.Bit()
	hasBeam := r.Bit()
	hasExt := r.Bit()
	var res TRPResult
	switch r.Constrained(0, 4) {
	case 0:
		res.Type = MeasULAoA
		res.AoA = readULAoA(r)
	case 1:
		res.Type = MeasULSRSRSRP
		v := int(r.Constrained(0, 126))
		res.RSRP = &v
	case 2:
		res.Type = MeasULRTOA
		res.RTOA = readTimingMeasurement(r)
	case 3:
		res.Type = MeasGNBRxTxTimeDiff
		res.RTOA = readTimingMeasurement(r)
	default:
		f := readField(r)
		res.Type, res.RawID, res.Raw = -1, f.ID, f.Value
	}
	readTimeStamp(r, &res)
	if hasQuality {
		q := readQuality(r)
		res.Quality = &q
	}
	if hasBeam {
		res.BeamSSB = readBeamInfo(r)
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return res
}

func readULAoA(r *aper.Reader) *AngleOfArrival {
	ext := r.Bit()
	hasZenith := r.Bit()
	hasLCS := r.Bit()
	hasExt := r.Bit()
	a := &AngleOfArrival{Azimuth: int(r.Constrained(0, 3599))}
	if hasZenith {
		z := int(r.Constrained(0, 1799))
		a.Zenith = &z
	}
	if hasLCS {
		lext := r.Bit()
		lhasExt := r.Bit()
		a.LCS = &LCSToGCS{Alpha: int(r.Constrained(0, 3599)), Beta: int(r.Constrained(0, 3599)), Gamma: int(r.Constrained(0, 3599))}
		if lhasExt {
			readExtensionContainer(r)
		}
		r.SkipExtensions(lext)
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return a
}

// timingRanges are the upper bounds of ULRTOAMeas and GNBRxTxTimeDiffMeas
// for k = 0..5.
var timingRanges = [...]int64{1970049, 985025, 492513, 246257, 123129, 61565}

// readTimingMeasurement reads an UL-RTOAMeasurement or a GNB-RxTxTimeDiff:
// the same structure with a timing CHOICE, additional paths and
// extensions.
func readTimingMeasurement(r *aper.Reader) *TimingReport {
	ext := r.Bit()
	hasPaths := r.Bit()
	hasExt := r.Bit()
	t := readTimingChoice(r)
	if hasPaths {
		n := r.Length(1, maxNoPath)
		for range n {
			pext := r.Bit()
			hasPathQuality := r.Bit()
			pathExt := r.Bit()
			readRelativePathDelay(r)
			if hasPathQuality {
				readQuality(r)
			}
			if pathExt {
				readExtensionContainer(r)
			}
			r.SkipExtensions(pext)
		}
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return t
}

func readTimingChoice(r *aper.Reader) *TimingReport {
	k := int(r.Constrained(0, 6))
	if k == 6 {
		// Finer granularity (k = -1..-6) in an extension: not used.
		readField(r)
		r.Fail(fmt.Errorf("%w: timing report with negative k", ErrUnsupportedChoice))
		return nil
	}
	return &TimingReport{K: k, Value: int(r.Constrained(0, timingRanges[k]))}
}

var pathDelayRanges = [...]int64{16351, 8176, 4088, 2044, 1022, 511}

func readRelativePathDelay(r *aper.Reader) {
	k := r.Constrained(0, 6)
	if k == 6 {
		readField(r)
		return
	}
	r.Constrained(0, pathDelayRanges[k])
}

var timingResolutions = [...]float64{0.1, 1, 10, 30}

func readQuality(r *aper.Reader) Quality {
	switch r.Constrained(0, 2) {
	case 0:
		ext := r.Bit()
		hasExt := r.Bit()
		q := Quality{Timing: true, Value: int(r.Constrained(0, 31))}
		res := r.Enumerated(4, true)
		if res < len(timingResolutions) {
			q.Resolution = timingResolutions[res]
		}
		if hasExt {
			readExtensionContainer(r)
		}
		r.SkipExtensions(ext)
		return q
	case 1:
		ext := r.Bit()
		hasZenith := r.Bit()
		hasExt := r.Bit()
		q := Quality{Value: int(r.Constrained(0, 255))}
		if hasZenith {
			r.Constrained(0, 255)
		}
		if r.Enumerated(1, true) == 0 {
			q.Resolution = 0.1
		}
		if hasExt {
			readExtensionContainer(r)
		}
		r.SkipExtensions(ext)
		return q
	}
	readField(r)
	return Quality{}
}

var slotSCS = [...]int{15, 30, 60, 120}

func readTimeStamp(r *aper.Reader, res *TRPResult) {
	ext := r.Bit()
	hasTime := r.Bit()
	hasExt := r.Bit()
	res.SFN = int(r.Constrained(0, 1023))
	choice := r.Constrained(0, 4)
	if choice < 4 {
		res.SCS = slotSCS[choice]
		res.Slot = int(r.Constrained(0, int64(10<<choice)-1))
	} else {
		readField(r)
	}
	if hasTime {
		r.FixedBitString(64)
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
}

func readBeamInfo(r *aper.Reader) *int {
	ext := r.Bit()
	hasPRS := r.Bit()
	hasSet := r.Bit()
	hasSSB := r.Bit()
	hasExt := r.Bit()
	if hasPRS {
		r.Constrained(0, 63)
	}
	if hasSet {
		r.Constrained(0, 7)
	}
	var ssb *int
	if hasSSB {
		v := int(r.Constrained(0, 63))
		ssb = &v
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return ssb
}

// parseUplink decodes the messages of the uplink procedures. ok is false
// for a PDU of another procedure.
func parseUplink(p *PDU, d *ieReader) (any, bool) {
	cause := func(c *Cause) { d.mandatory(IDCause, func(r *aper.Reader) { *c = readCause(r) }) }
	diagnostics := func() { d.optional(IDCriticalityDiagnostics, readCriticalityDiagnostics) }
	lmfID := func(v *int) { d.mandatory(IDLMFMeasurementID, func(r *aper.Reader) { *v = readMeasurementID(r) }) }
	ranID := func(v *int) { d.mandatory(IDRANMeasurementID, func(r *aper.Reader) { *v = readMeasurementID(r) }) }
	switch {
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcTRPInformationExchange:
		v := &TRPInformationRequest{TransactionID: p.TransactionID}
		d.optional(IDTRPList, func(r *aper.Reader) {
			n := r.Length(1, maxTRPs)
			for range n {
				ext := r.Bit()
				hasExt := r.Bit()
				v.TRPs = append(v.TRPs, readTRPID(r))
				if hasExt {
					readExtensionContainer(r)
				}
				r.SkipExtensions(ext)
				if r.Err() != nil {
					return
				}
			}
		})
		d.mandatory(IDTRPInformationTypeListTRPReq, func(r *aper.Reader) {
			n := r.Length(1, maxTRPInfoTypes)
			for range n {
				f := readField(r)
				ir := aper.NewReader(f.Value)
				v.Types = append(v.Types, TRPInformationType(ir.Enumerated(trpInfoRoots, true)))
				if err := ir.Err(); err != nil {
					r.Fail(err)
					return
				}
			}
		})
		return v, true
	case p.Type == SuccessfulOutcome && p.ProcedureCode == ProcTRPInformationExchange:
		v := &TRPInformationResponse{TransactionID: p.TransactionID}
		d.mandatory(IDTRPInformationListTRPResp, func(r *aper.Reader) { v.TRPs = readTRPInformationList(r) })
		diagnostics()
		return v, true
	case p.Type == UnsuccessfulOutcome && p.ProcedureCode == ProcTRPInformationExchange:
		v := &TRPInformationFailure{TransactionID: p.TransactionID}
		cause(&v.Cause)
		diagnostics()
		return v, true
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcPositioningInformationExch:
		d.find(IDRequestedSRSTransmissionCharacteristics)
		return &PositioningInformationRequest{TransactionID: p.TransactionID}, true
	case p.Type == SuccessfulOutcome && p.ProcedureCode == ProcPositioningInformationExch:
		v := &PositioningInformationResponse{TransactionID: p.TransactionID}
		if ie := d.find(IDSRSConfiguration); ie != nil {
			v.SRSConfiguration = ie.Value
		}
		if ie := d.find(IDSFNInitialisationTime); ie != nil {
			v.SFNInitialisation = ie.Value
		}
		diagnostics()
		return v, true
	case p.Type == UnsuccessfulOutcome && p.ProcedureCode == ProcPositioningInformationExch:
		v := &PositioningInformationFailure{TransactionID: p.TransactionID}
		cause(&v.Cause)
		diagnostics()
		return v, true
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcPositioningActivation:
		v := &PositioningActivationRequest{TransactionID: p.TransactionID}
		d.mandatory(IDSRSType, func(r *aper.Reader) {
			switch r.Constrained(0, 2) {
			case 0:
				ext := r.Bit()
				hasExt := r.Bit()
				v.SRS.ResourceSetID = int(r.ExtConstrained(0, 15))
				if hasExt {
					readExtensionContainer(r)
				}
				r.SkipExtensions(ext)
			case 1:
				ext := r.Bit()
				hasTrigger := r.Bit()
				hasExt := r.Bit()
				r.Enumerated(1, true)
				if hasTrigger || hasExt {
					r.Fail(fmt.Errorf("%w: SRS resource trigger", ErrUnsupportedChoice))
					return
				}
				r.SkipExtensions(ext)
				v.SRS.Aperiodic = true
			default:
				readField(r)
			}
		})
		d.find(IDActivationTime)
		return v, true
	case p.Type == SuccessfulOutcome && p.ProcedureCode == ProcPositioningActivation:
		v := &PositioningActivationResponse{TransactionID: p.TransactionID}
		diagnostics()
		d.find(IDSystemFrameNumber)
		d.find(IDSlotNumber)
		return v, true
	case p.Type == UnsuccessfulOutcome && p.ProcedureCode == ProcPositioningActivation:
		v := &PositioningActivationFailure{TransactionID: p.TransactionID}
		cause(&v.Cause)
		diagnostics()
		return v, true
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcPositioningDeactivation:
		v := &PositioningDeactivation{TransactionID: p.TransactionID}
		d.mandatory(IDAbortTransmission, func(r *aper.Reader) {
			switch r.Constrained(0, 2) {
			case 0:
				v.ResourceSetID = int(r.ExtConstrained(0, 15))
			case 1:
				v.ReleaseAll = true
			default:
				readField(r)
			}
		})
		return v, true
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcMeasurement:
		v := &MeasurementRequest{TransactionID: p.TransactionID}
		lmfID(&v.LMFMeasurementID)
		d.mandatory(IDTRPMeasurementRequestList, func(r *aper.Reader) {
			n := r.Length(1, maxNoOfMeasTRPs)
			for range n {
				ext := r.Bit()
				hasWindow := r.Bit()
				hasExt := r.Bit()
				v.TRPs = append(v.TRPs, readTRPID(r))
				if hasWindow {
					wext := r.Bit()
					whasExt := r.Bit()
					r.ExtConstrained(-3841, 3841)
					r.ExtConstrained(1, 246)
					if whasExt {
						readExtensionContainer(r)
					}
					r.SkipExtensions(wext)
				}
				if hasExt {
					readExtensionContainer(r)
				}
				r.SkipExtensions(ext)
				if r.Err() != nil {
					return
				}
			}
		})
		var report int
		d.mandatory(IDReportCharacteristics, func(r *aper.Reader) { report = r.Enumerated(2, true) })
		v.Periodic = report == reportPeriodic
		if v.Periodic {
			d.mandatory(IDMeasurementPeriodicity, func(r *aper.Reader) { v.Periodicity = r.Enumerated(periodicityRoots, true) })
		}
		d.mandatory(IDTRPMeasurementQuantities, func(r *aper.Reader) {
			n := r.Length(1, maxNoPosMeas)
			for range n {
				ext := r.Bit()
				hasGranularity := r.Bit()
				hasExt := r.Bit()
				q := TRPMeasurementQuantity{Type: TRPMeasurementType(r.Enumerated(measTypeRoots, true))}
				if hasGranularity {
					g := int(r.Constrained(0, 5))
					q.Granularity = &g
				}
				if hasExt {
					readExtensionContainer(r)
				}
				r.SkipExtensions(ext)
				if r.Err() != nil {
					return
				}
				v.Quantities = append(v.Quantities, q)
			}
		})
		if ie := d.find(IDSFNInitialisationTime); ie != nil {
			v.SFNInitialisation = ie.Value
		}
		if ie := d.find(IDSRSConfiguration); ie != nil {
			v.SRSConfiguration = ie.Value
		}
		for _, id := range []int{IDMeasurementBeamInfoRequest, IDSystemFrameNumber, IDSlotNumber} {
			d.find(id)
		}
		return v, true
	case (p.Type == SuccessfulOutcome && p.ProcedureCode == ProcMeasurement) ||
		(p.Type == InitiatingMessage && p.ProcedureCode == ProcMeasurementReport):
		v := &MeasurementResponse{TransactionID: p.TransactionID, Report: p.ProcedureCode == ProcMeasurementReport}
		lmfID(&v.LMFMeasurementID)
		ranID(&v.RANMeasurementID)
		read := func(r *aper.Reader) { v.TRPs = readTRPMeasurementList(r) }
		if v.Report {
			d.mandatory(IDTRPMeasurementReportList, read)
		} else {
			d.optional(IDTRPMeasurementResponseList, read)
			diagnostics()
		}
		return v, true
	case p.Type == UnsuccessfulOutcome && p.ProcedureCode == ProcMeasurement:
		v := &MeasurementFailure{TransactionID: p.TransactionID}
		lmfID(&v.LMFMeasurementID)
		cause(&v.Cause)
		diagnostics()
		return v, true
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcMeasurementFailureIndication:
		v := &MeasurementFailureIndication{TransactionID: p.TransactionID}
		lmfID(&v.LMFMeasurementID)
		ranID(&v.RANMeasurementID)
		cause(&v.Cause)
		return v, true
	case p.Type == InitiatingMessage && p.ProcedureCode == ProcMeasurementAbort:
		v := &MeasurementAbort{TransactionID: p.TransactionID}
		lmfID(&v.LMFMeasurementID)
		ranID(&v.RANMeasurementID)
		return v, true
	}
	return nil, false
}
