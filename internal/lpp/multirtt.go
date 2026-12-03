// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package lpp

import (
	"fmt"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/uper"
)

// NR Multi-RTT in LPP (clause 6.5.12): capabilities, location information
// request and the UE Rx-Tx time difference measurements, with the Rel-18 NTN
// subframe offset and DL timing drift (TS 38.215 clauses 5.1.46, 5.1.47).

// Limits (clause 6.5.12 and 6.4.3).
const (
	maxTRPs              = 256 // nrMaxTRPs-r16
	maxResourceID        = 63  // nrMaxNumDL-PRS-ResourcesPerSet-1-r16
	maxResourceSetID     = 7   // nrMaxNumDL-PRS-ResourceSetsPerTRP-1-r16
	maxARFCN             = 3279165
	maxPCI               = 1007
	rxTxGranularityRoots = 6
)

// rxTxTop are the largest values of nr-UE-RxTxTimeDiff for k = 0..5 and
// for k = -6..-1 (the Rel-18 extension alternatives).
var (
	rxTxTop    = [...]int64{1970049, 985025, 492513, 246257, 123129, 61565}
	rxTxTopExt = [...]int64{126083073, 63041537, 31520769, 15760385, 7880193, 3940097}
)

// RequestCapabilities is a RequestCapabilities (clause 6.3.1) asking for the
// NR Multi-RTT capabilities.
type RequestCapabilities struct {
	MultiRTT bool
}

func (m *RequestCapabilities) encode(w *uper.Writer) {
	w.Bit(m.MultiRTT) // extension additions follow
	for range 5 {
		w.Bit(false) // commonIEs, a-gnss, otdoa, ecid, epdu
	}
	if !m.MultiRTT {
		return
	}
	g := encodeGroup(w, func(g *uper.Writer) {
		// nr-ECID, nr-Multi-RTT, nr-DL-AoD, nr-DL-TDOA, nr-UL
		g.Bits(0b01000, 5)
		g.Bit(false) // NR-Multi-RTT-RequestCapabilities-r16 ::= SEQUENCE { ... }
	})
	w.Extensions([][]byte{nil, g})
}

// ProvideCapabilities is a ProvideCapabilities (clause 6.3.2). Only the
// presence of the NR Multi-RTT capabilities is decoded.
type ProvideCapabilities struct {
	MultiRTT bool
	// Partial is set when the UE also gave root capabilities (A-GNSS,
	// OTDOA, E-CID, EPDU): they are not decoded, nor what follows them.
	Partial bool
}

func decodeProvideCapabilities(r *uper.Reader) (*ProvideCapabilities, error) {
	ext := r.Bit()
	p := rootPresent(r, 5)
	if p[0] {
		r.Extensions(r.Bit()) // CommonIEsProvideCapabilities: extensions only
	}
	m := &ProvideCapabilities{}
	if p[1] || p[2] || p[3] || p[4] {
		m.Partial = true
		return m, nil
	}
	if g := uper.Group(r.Extensions(ext), 1); g != nil {
		gr := uper.NewReader(g)
		present := rootPresent(gr, 5)
		m.MultiRTT = present[1]
	}
	return m, r.Err()
}

// LocationInformationType (clause 6.4.1).
type LocationInformationType int

const (
	LocationEstimateRequired LocationInformationType = iota
	LocationMeasurementsRequired
	LocationEstimatePreferred
	LocationMeasurementsPreferred
)

// RequestLocationInformation is a RequestLocationInformation (clause 6.3.5)
// for NR Multi-RTT.
type RequestLocationInformation struct {
	Type LocationInformationType
	// ResponseTime in seconds, 1..128; 0 leaves the QoS out.
	ResponseTime int
	MultiRTT     *MultiRTTRequest
}

// MultiRTTRequest is an NR-Multi-RTT-RequestLocationInformation-r16
// (clause 6.5.12.5).
type MultiRTTRequest struct {
	// MeasurementInfo asks for the DL-PRS resource and resource set IDs of
	// each measurement.
	MeasurementInfo bool
	// AssistanceAvailability says the UE may request assistance data.
	AssistanceAvailability bool
	// MaxPerTRP limits the measurements per TRP, 1..4; 0 leaves it out.
	MaxPerTRP int
	// Granularity is timingReportingGranularityFactor, 0..5, or nil.
	Granularity *int
	// NTN asks for the Rel-18 NTN measurements (subframe offset and DL
	// timing drift).
	NTN bool
}

func (m *RequestLocationInformation) encode(w *uper.Writer) {
	w.Bit(m.MultiRTT != nil)
	w.Bits(0b10000, 5) // commonIEs only in the root
	// CommonIEsRequestLocationInformation
	w.Bit(false)
	w.Bits(0, 3) // triggeredReporting, periodicalReporting, additionalInformation
	w.Bit(m.ResponseTime > 0)
	w.Bits(0, 3) // environment, locationCoordinateTypes, velocityTypes
	w.Enumerated(int(m.Type), 4, true)
	if m.ResponseTime > 0 {
		w.Bit(false)     // QoS extension bit
		w.Bits(0b001, 3) // responseTime only
		w.Bit(false)     // verticalCoordinateRequest
		w.Bit(false)     // ResponseTime extension bit
		w.Constrained(int64(m.ResponseTime), 1, 128)
		w.Bit(false) // velocityRequest
	}
	if m.MultiRTT == nil {
		return
	}
	g := encodeGroup(w, func(g *uper.Writer) {
		g.Bits(0b0100, 4) // nr-ECID, nr-Multi-RTT, nr-DL-AoD, nr-DL-TDOA
		m.MultiRTT.encode(g)
	})
	w.Extensions([][]byte{nil, g})
}

func (q *MultiRTTRequest) encode(w *uper.Writer) {
	w.Bit(q.NTN)
	w.Bit(q.MeasurementInfo)
	w.Bit(false) // additionalPaths
	// nr-UE-RxTxTimeDiffMeasurementInfoRequest is ENUMERATED { true }: no bits.
	w.BitString(0, 1, 1, 8) // nr-RequestedMeasurements: none of the optional ones
	w.Bit(q.AssistanceAvailability)
	w.Bit(q.MaxPerTRP > 0)
	w.Bit(q.Granularity != nil)
	if q.MaxPerTRP > 0 {
		w.Constrained(int64(q.MaxPerTRP), 1, 4)
	}
	if q.Granularity != nil {
		w.Constrained(int64(*q.Granularity), 0, 5)
	}
	if q.NTN {
		ntn := encodeGroup(w, func(g *uper.Writer) {
			g.Bit(true) // nr-NTN-UE-RxTxMeasurementsRequest-r18 ENUMERATED { requested }
		})
		w.Extensions([][]byte{nil, nil, ntn})
	}
}

// ProvideLocationInformation is a ProvideLocationInformation (clause
// 6.3.6) with NR Multi-RTT content.
type ProvideLocationInformation struct {
	// LocationError is the locationfailurecause of the common IEs.
	LocationError *int
	MultiRTT      *MultiRTTMeasurements
	MultiRTTError *MultiRTTError
}

// MultiRTTMeasurements is an NR-Multi-RTT-SignalMeasurementInformation-r16.
type MultiRTTMeasurements struct {
	Elements []MultiRTTElement
	// NTAOffset is nr-NTA-Offset (0 nTA1 .. 3 nTA4), or nil.
	NTAOffset *int
}

// MultiRTTElement is an NR-Multi-RTT-MeasElement-r16.
type MultiRTTElement struct {
	DLPRSID       int
	PCI           *int
	CGI           *NCGI
	ARFCN         *int
	ResourceID    *int
	ResourceSetID *int
	RxTx          RxTxReport
	TimeStamp     TimeStamp
	Quality       TimingQuality
	RSRP          *int
	NTN           *NTNRxTx
}

// RxTxReport is a reported UE Rx-Tx time difference: step 2^K Tc.
type RxTxReport struct {
	K     int // -6..5
	Value int64
}

// TimeStamp is an NR-TimeStamp-r16 (clause 6.4.3).
type TimeStamp struct {
	DLPRSID int
	PCI     *int
	ARFCN   *int
	SFN     int
	SCS     int // kHz: 15, 30, 60, 120
	Slot    int
}

// TimingQuality is an NR-TimingQuality-r16.
type TimingQuality struct {
	Value      int // 0..31
	Resolution int // 0 mdot1 (0.1 m), 1 m1, 2 m10, 3 m30
}

var qualityResolution = [...]float64{0.1, 1, 10, 30}

// Metres is the timing quality as a distance.
func (q TimingQuality) Metres() float64 {
	if q.Resolution < 0 || q.Resolution >= len(qualityResolution) {
		return 0
	}
	return float64(q.Value) * qualityResolution[q.Resolution]
}

// NTNRxTx is an NR-NTN-UE-RxTxMeasurements-r18.
type NTNRxTx struct {
	SubframeOffset int // 0..542 subframes (TS 38.215 clause 5.1.46)
	DLTimingDrift  int // -265..265, 0.1 ppm (TS 38.215 clause 5.1.47)
}

// MultiRTTError is an NR-Multi-RTT-Error-r16: one of the two causes.
type MultiRTTError struct {
	ServerCause *int
	TargetCause *int // 0 undefined, 1 dl-assistance-data-missing, 2 unableToMeasureAnyTRP, ...
}

func (e *MultiRTTError) String() string {
	switch {
	case e.TargetCause != nil:
		names := [...]string{"undefined", "dl-assistance-data-missing", "unableToMeasureAnyTRP", "attemptedButUnableToMeasureSomeNeighbourTRPs", "ul-srs-configuration-missing", "unableToTransmit-ul-srs"}
		if c := *e.TargetCause; c >= 0 && c < len(names) {
			return "target device: " + names[c]
		}
		return fmt.Sprintf("target device: cause %d", *e.TargetCause)
	case e.ServerCause != nil:
		return fmt.Sprintf("location server: cause %d", *e.ServerCause)
	}
	return "no cause"
}

// NCGI is an NCGI-r15.
type NCGI struct {
	MCC, MNC string
	CellID   uint64 // 36 bits
}

func (m *ProvideLocationInformation) encode(w *uper.Writer) {
	multi := m.MultiRTT != nil || m.MultiRTTError != nil
	w.Bit(multi)
	w.Bit(m.LocationError != nil)
	w.Bits(0, 4)
	if m.LocationError != nil {
		w.Bit(false)
		w.Bits(0b001, 3) // locationError only
		w.Bit(false)     // LocationError extension bit
		w.Enumerated(*m.LocationError, 4, true)
	}
	if !multi {
		return
	}
	g := encodeGroup(w, func(g *uper.Writer) {
		g.Bits(0b0100, 4)
		g.Bit(false) // NR-Multi-RTT-ProvideLocationInformation-r16 extension bit
		g.Bit(m.MultiRTT != nil)
		g.Bit(m.MultiRTTError != nil)
		if m.MultiRTT != nil {
			m.MultiRTT.encode(g)
		}
		if e := m.MultiRTTError; e != nil {
			g.Bit(false) // CHOICE extension bit
			if e.TargetCause != nil {
				g.Constrained(1, 0, 1)
				g.Bit(false)
				g.Enumerated(*e.TargetCause, 6, true)
			} else {
				g.Constrained(0, 0, 1)
				g.Bit(false)
				cause := 0
				if e.ServerCause != nil {
					cause = *e.ServerCause
				}
				g.Enumerated(cause, 3, true)
			}
		}
	})
	w.Extensions([][]byte{nil, g})
}

func (s *MultiRTTMeasurements) encode(w *uper.Writer) {
	w.Bit(false)
	w.Bit(s.NTAOffset != nil)
	w.ConstrainedLength(len(s.Elements), 1, maxTRPs)
	for i := range s.Elements {
		s.Elements[i].encode(w)
	}
	if s.NTAOffset != nil {
		w.Enumerated(*s.NTAOffset, 4, true)
	}
}

func (e *MultiRTTElement) encode(w *uper.Writer) {
	w.Bit(e.NTN != nil)
	for _, p := range []bool{e.PCI != nil, e.CGI != nil, e.ARFCN != nil, e.ResourceID != nil, e.ResourceSetID != nil, false, e.RSRP != nil, false} {
		w.Bit(p)
	}
	w.Constrained(int64(e.DLPRSID), 0, 255)
	if e.PCI != nil {
		w.Constrained(int64(*e.PCI), 0, maxPCI)
	}
	if e.CGI != nil {
		encodeNCGI(w, e.CGI)
	}
	if e.ARFCN != nil {
		w.Constrained(int64(*e.ARFCN), 0, maxARFCN)
	}
	if e.ResourceID != nil {
		w.Constrained(int64(*e.ResourceID), 0, maxResourceID)
	}
	if e.ResourceSetID != nil {
		w.Constrained(int64(*e.ResourceSetID), 0, maxResourceSetID)
	}
	encodeRxTx(w, e.RxTx)
	e.TimeStamp.encode(w)
	w.Bit(false)
	w.Constrained(int64(e.Quality.Value), 0, 31)
	w.Enumerated(e.Quality.Resolution, 4, true)
	if e.RSRP != nil {
		w.Constrained(int64(*e.RSRP), 0, 126)
	}
	if e.NTN != nil {
		g := encodeGroup(w, func(g *uper.Writer) {
			g.Bits(0b0000001, 7) // nr-NTN-UE-RxTxMeasurements-r18 only
			g.Constrained(int64(e.NTN.SubframeOffset), 0, 542)
			g.Constrained(int64(e.NTN.DLTimingDrift), -265, 265)
		})
		w.Extensions([][]byte{nil, g})
	}
}

func encodeRxTx(w *uper.Writer, v RxTxReport) {
	switch {
	case v.K >= 0 && v.K <= 5:
		w.Choice(v.K, rxTxGranularityRoots, true)
		w.Constrained(v.Value, 0, rxTxTop[v.K])
	case v.K >= -6 && v.K < 0:
		w.Bit(true)
		w.SmallNumber(uint64(v.K + 6))
		ot, err := uper.Encode(func(o *uper.Writer) { o.Constrained(v.Value, 0, rxTxTopExt[v.K+6]) })
		if err != nil {
			w.Fail(err)
			return
		}
		w.OpenType(ot)
	default:
		w.Fail(fmt.Errorf("%w: Rx-Tx granularity %d", uper.ErrRange, v.K))
	}
}

func (t *TimeStamp) encode(w *uper.Writer) {
	w.Bit(false)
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
	w.Constrained(int64(t.SFN), 0, 1023)
	index, slots := slotChoice(t.SCS)
	if index < 0 {
		w.Fail(fmt.Errorf("%w: subcarrier spacing %d kHz", uper.ErrRange, t.SCS))
		return
	}
	w.Choice(index, 4, false)
	w.Constrained(int64(t.Slot), 0, int64(slots-1))
}

// slotChoice is the nr-Slot-r16 alternative of a subcarrier spacing and the
// number of slots in its 10 ms frame.
func slotChoice(scs int) (index, slots int) {
	switch scs {
	case 15:
		return 0, 10
	case 30:
		return 1, 20
	case 60:
		return 2, 40
	case 120:
		return 3, 80
	}
	return -1, 0
}

func encodeNCGI(w *uper.Writer, c *NCGI) {
	if len(c.MCC) != 3 || len(c.MNC) < 2 || len(c.MNC) > 3 {
		w.Fail(fmt.Errorf("%w: PLMN %s-%s", uper.ErrRange, c.MCC, c.MNC))
		return
	}
	for _, d := range c.MCC {
		w.Constrained(int64(d-'0'), 0, 9)
	}
	w.ConstrainedLength(len(c.MNC), 2, 3)
	for _, d := range c.MNC {
		w.Constrained(int64(d-'0'), 0, 9)
	}
	w.Bits(c.CellID, 36)
}

func decodeNCGI(r *uper.Reader) *NCGI {
	c := &NCGI{}
	digits := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte('0' + r.Constrained(0, 9))
		}
		return string(b)
	}
	c.MCC = digits(3)
	c.MNC = digits(r.ConstrainedLength(2, 3))
	c.CellID = r.Bits(36)
	return c
}

func decodeProvideLocationInformation(r *uper.Reader) (*ProvideLocationInformation, error) {
	ext := r.Bit()
	p := rootPresent(r, 5)
	m := &ProvideLocationInformation{}
	if p[0] {
		cext := r.Bit()
		cp := rootPresent(r, 3)
		if cp[0] || cp[1] {
			return m, fmt.Errorf("%w: location or velocity estimate", ErrUnsupported)
		}
		if cp[2] {
			lext := r.Bit()
			v := r.Enumerated(4, true)
			m.LocationError = &v
			r.Extensions(lext)
		}
		r.Extensions(cext)
	}
	if p[1] || p[2] || p[3] || p[4] {
		return m, fmt.Errorf("%w: A-GNSS, OTDOA, E-CID or EPDU location information", ErrUnsupported)
	}
	g := uper.Group(r.Extensions(ext), 1)
	if r.Err() != nil || g == nil {
		return m, r.Err()
	}
	gr := uper.NewReader(g)
	present := rootPresent(gr, 4)
	if !present[1] {
		return m, gr.Err()
	}
	if present[0] {
		return m, fmt.Errorf("%w: NR E-CID location information before Multi-RTT", ErrUnsupported)
	}
	mext := gr.Bit()
	mp := rootPresent(gr, 2)
	var err error
	if mp[0] {
		m.MultiRTT, err = decodeMultiRTTMeasurements(gr)
		if err != nil {
			return m, err
		}
	}
	if mp[1] {
		m.MultiRTTError = decodeMultiRTTError(gr)
	}
	gr.Extensions(mext)
	return m, gr.Err()
}

func decodeMultiRTTError(r *uper.Reader) *MultiRTTError {
	index, extension := r.Choice(2, true)
	e := &MultiRTTError{}
	if extension {
		r.OpenType()
		return e
	}
	sext := r.Bit()
	if index == 0 {
		v := r.Enumerated(3, true)
		e.ServerCause = &v
	} else {
		v := r.Enumerated(6, true)
		e.TargetCause = &v
	}
	r.Extensions(sext)
	return e
}

func decodeMultiRTTMeasurements(r *uper.Reader) (*MultiRTTMeasurements, error) {
	ext := r.Bit()
	hasNTA := r.Bit()
	n := r.ConstrainedLength(1, maxTRPs)
	s := &MultiRTTMeasurements{}
	for range n {
		e, err := decodeMultiRTTElement(r)
		if err != nil {
			return s, err
		}
		s.Elements = append(s.Elements, e)
		if r.Err() != nil {
			return s, r.Err()
		}
	}
	if hasNTA {
		v := r.Enumerated(4, true)
		s.NTAOffset = &v
	}
	r.Extensions(ext)
	return s, r.Err()
}

// optInt reads an optional INTEGER (0..ub).
func optInt(r *uper.Reader, present bool, ub int64) *int {
	if !present {
		return nil
	}
	v := int(r.Constrained(0, ub))
	return &v
}

func decodeMultiRTTElement(r *uper.Reader) (MultiRTTElement, error) {
	ext := r.Bit()
	p := rootPresent(r, 8)
	e := MultiRTTElement{DLPRSID: int(r.Constrained(0, 255))}
	e.PCI = optInt(r, p[0], maxPCI)
	if p[1] {
		e.CGI = decodeNCGI(r)
	}
	e.ARFCN = optInt(r, p[2], maxARFCN)
	e.ResourceID = optInt(r, p[3], maxResourceID)
	e.ResourceSetID = optInt(r, p[4], maxResourceSetID)
	e.RxTx = decodeRxTx(r, rxTxTop[:], rxTxTopExt[:])
	if p[5] {
		skipAdditionalPaths(r)
	}
	e.TimeStamp = decodeTimeStamp(r)
	qext := r.Bit()
	e.Quality = TimingQuality{Value: int(r.Constrained(0, 31)), Resolution: r.Enumerated(4, true)}
	r.Extensions(qext)
	e.RSRP = optInt(r, p[6], 126)
	if p[7] {
		skipAdditionalMeasurements(r)
	}
	if g := uper.Group(r.Extensions(ext), 1); g != nil {
		ntn, err := decodeElementR18(g)
		if err != nil {
			return e, err
		}
		e.NTN = ntn
	}
	return e, r.Err()
}

// decodeElementR18 reads the Rel-18 extension group of a measurement
// element as far as the NTN measurements.
func decodeElementR18(g []byte) (*NTNRxTx, error) {
	r := uper.NewReader(g)
	p := rootPresent(r, 7)
	if !p[6] {
		return nil, r.Err()
	}
	// p[0]: nr-MeasBasedOnAggregatedResources-r18 ENUMERATED { true }: no bits.
	if p[1] || p[4] {
		return nil, fmt.Errorf("%w: aggregated DL-PRS or RSCP samples before the NTN measurements", ErrUnsupported)
	}
	if p[2] {
		r.Constrained(0, 3599) // nr-RSCP-r18
	}
	if p[3] {
		pext := r.Bit()
		r.Constrained(0, 179)
		r.Enumerated(2, true)
		r.Extensions(pext)
	}
	if p[5] {
		r.Constrained(0, 1) // single or multiple hop
	}
	ntn := &NTNRxTx{SubframeOffset: int(r.Constrained(0, 542)), DLTimingDrift: int(r.Constrained(-265, 265))}
	return ntn, r.Err()
}

// decodeRxTx reads a timing CHOICE with six root granularities k0..k5 and
// six Rel-18 ones k-6..k-1.
func decodeRxTx(r *uper.Reader, top, topExt []int64) RxTxReport {
	index, extension := r.Choice(rxTxGranularityRoots, true)
	if !extension {
		return RxTxReport{K: index, Value: r.Constrained(0, top[index])}
	}
	ot := r.OpenType()
	k := index - rxTxGranularityRoots
	if k >= len(topExt) {
		r.Fail(fmt.Errorf("%w: Rx-Tx granularity alternative %d", ErrUnsupported, index))
		return RxTxReport{}
	}
	or := uper.NewReader(ot)
	v := or.Constrained(0, topExt[k])
	if or.Err() != nil {
		r.Fail(or.Err())
	}
	return RxTxReport{K: k - 6, Value: v}
}

var (
	pathTop        = []int64{16351, 8176, 4088, 2044, 1022, 511}
	pathTopExt     = []int64{1046401, 523201, 261601, 130801, 65401, 32701}
	additionTop    = []int64{8191, 4095, 2047, 1023, 511, 255}
	additionTopExt = []int64{524224, 262112, 131056, 65528, 32764, 16382}
)

func skipAdditionalPaths(r *uper.Reader) {
	n := r.ConstrainedLength(1, 2)
	for range n {
		ext := r.Bit()
		hasQuality := r.Bit()
		decodeRxTx(r, pathTop, pathTopExt)
		if hasQuality {
			qext := r.Bit()
			r.Constrained(0, 31)
			r.Enumerated(4, true)
			r.Extensions(qext)
		}
		r.Extensions(ext)
	}
}

func skipAdditionalMeasurements(r *uper.Reader) {
	n := r.ConstrainedLength(1, 3)
	for range n {
		ext := r.Bit()
		p := rootPresent(r, 4)
		optInt(r, p[0], maxResourceID)
		optInt(r, p[1], maxResourceSetID)
		optInt(r, p[2], 61)
		decodeRxTx(r, additionTop, additionTopExt)
		qext := r.Bit()
		r.Constrained(0, 31)
		r.Enumerated(4, true)
		r.Extensions(qext)
		if p[3] {
			skipAdditionalPaths(r)
		}
		decodeTimeStamp(r)
		r.Extensions(ext)
	}
}

func decodeTimeStamp(r *uper.Reader) TimeStamp {
	ext := r.Bit()
	p := rootPresent(r, 3)
	t := TimeStamp{DLPRSID: int(r.Constrained(0, 255))}
	t.PCI = optInt(r, p[0], maxPCI)
	if p[1] {
		decodeNCGI(r)
	}
	t.ARFCN = optInt(r, p[2], maxARFCN)
	t.SFN = int(r.Constrained(0, 1023))
	index, _ := r.Choice(4, false)
	t.SCS = 15 << index
	_, slots := slotChoice(t.SCS)
	t.Slot = int(r.Constrained(0, int64(slots-1)))
	r.Extensions(ext)
	return t
}
