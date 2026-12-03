// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrppa

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/aper"
)

const servingCellHex = "000066C00"

func ptr[T any](v T) *T { return &v }

func testCGI(t *testing.T) CGI {
	t.Helper()
	plmn, err := NewPLMN("001", "01")
	if err != nil {
		t.Fatal(err)
	}
	return CGI{PLMN: plmn, CellID: 0x000066C00}
}

// srsFromVectors returns the SRS configuration and SFN initialisation time
// of the reference POSITIONING INFORMATION RESPONSE.
func srsFromVectors(t *testing.T) *PositioningInformationResponse {
	t.Helper()
	return parse(t, vectors(t)["pos_info_response"]).(*PositioningInformationResponse)
}

func TestUplinkLMFEncodersMatchReference(t *testing.T) {
	v := vectors(t)
	srs := srsFromVectors(t)
	cases := map[string]interface{ Encode() ([]byte, error) }{
		"trp_info_request": &TRPInformationRequest{
			TransactionID: 11, Types: []TRPInformationType{TRPInfoNRPCI, TRPInfoNGRANCGI, TRPInfoARFCN, TRPInfoGeoCoord},
		},
		// TRP 300 and trp-type are extension values.
		"trp_info_request_list":         &TRPInformationRequest{TransactionID: 12, TRPs: []int{1, 300}, Types: []TRPInformationType{trpInfoRoots}},
		"pos_info_request":              &PositioningInformationRequest{TransactionID: 13},
		"pos_activation_semipersistent": &PositioningActivationRequest{TransactionID: 14, SRS: SRSType{ResourceSetID: 1}},
		"pos_activation_aperiodic":      &PositioningActivationRequest{TransactionID: 15, SRS: SRSType{Aperiodic: true}},
		"pos_deactivation":              &PositioningDeactivation{TransactionID: 16, ReleaseAll: true},
		"meas_request": &MeasurementRequest{
			TransactionID: 17, LMFMeasurementID: 7, TRPs: []int{1, 2, 3},
			Quantities:        []TRPMeasurementQuantity{{Type: MeasULRTOA, Granularity: ptr(0)}, {Type: MeasULSRSRSRP}},
			SFNInitialisation: srs.SFNInitialisation, SRSConfiguration: srs.SRSConfiguration,
		},
		"meas_abort": &MeasurementAbort{TransactionID: 18, LMFMeasurementID: 7, RANMeasurementID: 5464},
	}
	for name, m := range cases {
		got, err := m.Encode()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		equalHex(t, name, got, v[name])
	}
}

func referenceMeasurementResponse(t *testing.T) *MeasurementResponse {
	cell := testCGI(t)
	return &MeasurementResponse{
		TransactionID: 17, LMFMeasurementID: 7, RANMeasurementID: 5464,
		TRPs: []TRPMeasurement{
			{TRPID: 1, Cell: &cell, Results: []TRPResult{
				{
					Type: MeasULRTOA, RTOA: &TimingReport{K: 0, Value: 985100}, SFN: 512, Slot: 3, SCS: 15,
					Quality: &Quality{Timing: true, Value: 4, Resolution: 1},
				},
				{Type: MeasULSRSRSRP, RSRP: ptr(80), SFN: 512, Slot: 3, SCS: 15},
			}},
			{TRPID: 2, Results: []TRPResult{{Type: MeasULRTOA, RTOA: &TimingReport{K: 1, Value: 492600}, SFN: 512, Slot: 3, SCS: 15}}},
			{TRPID: 3, Results: []TRPResult{{
				Type: MeasULAoA, AoA: &AngleOfArrival{Azimuth: 450, Zenith: ptr(900), LCS: &LCSToGCS{Alpha: 100}},
				SFN: 512, Slot: 7, SCS: 30, Quality: &Quality{Value: 50, Resolution: 0.1}, BeamSSB: ptr(4),
			}}},
		},
	}
}

func TestUplinkGnbEncodersMatchReference(t *testing.T) {
	v := vectors(t)
	srs := srsFromVectors(t)
	notSupported := Cause{Group: CauseRadioNetwork, Value: CauseRadioRequestedItemNotSupported}
	cases := map[string]interface{ Encode() ([]byte, error) }{
		"trp_info_failure":        &TRPInformationFailure{TransactionID: 11, Cause: notSupported},
		"pos_info_response":       &PositioningInformationResponse{TransactionID: 13, SRSConfiguration: srs.SRSConfiguration, SFNInitialisation: srs.SFNInitialisation},
		"pos_info_failure":        &PositioningInformationFailure{TransactionID: 13, Cause: Cause{Group: CauseRadioNetwork, Value: CauseRadioRequestedItemTempUnavailable}},
		"pos_activation_response": &PositioningActivationResponse{TransactionID: 14},
		"meas_response":           referenceMeasurementResponse(t),
		"meas_failure":            &MeasurementFailure{TransactionID: 17, LMFMeasurementID: 7, Cause: notSupported},
	}
	for name, m := range cases {
		got, err := m.Encode()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		equalHex(t, name, got, v[name])
	}
}

func TestDecodeMeasurementResponse(t *testing.T) {
	got := parse(t, vectors(t)["meas_response"]).(*MeasurementResponse)
	if want := referenceMeasurementResponse(t); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestDecodeTRPInformationResponse(t *testing.T) {
	m := parse(t, vectors(t)["trp_info_response"]).(*TRPInformationResponse)
	if len(m.TRPs) != 3 {
		t.Fatalf("%d TRPs", len(m.TRPs))
	}
	first := m.TRPs[0]
	if first.ID != 1 || *first.PCI != 1 || *first.ARFCN != 368500 || first.CGI.NRCellHex() != servingCellHex || first.Position != nil {
		t.Errorf("TRP 1: %+v", first)
	}
	near := func(a, b, tol float64) bool { return math.Abs(a-b) <= tol }
	// NG-RANAccessPointPosition: 4900000 * 90 / 2^23, 609000 * 360 / 2^24.
	p := m.TRPs[1].Position
	if p == nil || !near(p.Latitude, 52.5713, 1e-4) || !near(p.Longitude, 13.0678, 1e-4) || p.Altitude != 40 || !near(p.Uncertainty, 15.94, 0.01) {
		t.Errorf("TRP 2 position: %+v", p)
	}
	// High accuracy: 1254130312 * 90 / 2^31, 159942810 * 180 / 2^31, 42.50 m.
	p = m.TRPs[2].Position
	if p == nil || !near(p.Latitude, 52.5600, 1e-4) || !near(p.Longitude, 13.40625, 1e-4) || p.Altitude != 42.5 || !near(p.Uncertainty, 0.36, 0.01) {
		t.Errorf("TRP 3 position: %+v", p)
	}
}

func TestTRPInformationResponseRoundTrip(t *testing.T) {
	cell := testCGI(t)
	in := &TRPInformationResponse{TransactionID: 3, TRPs: []TRP{
		{ID: 1, PCI: ptr(1), CGI: &cell, ARFCN: ptr(368500)},
		{ID: 70000 - 4465, Position: &TRPPosition{Latitude: 52.52, Longitude: 13.405, Altitude: 35.25, Uncertainty: 0.5}},
	}}
	b, err := in.Encode()
	if err != nil {
		t.Fatal(err)
	}
	out := parse(t, b).(*TRPInformationResponse)
	if out.TRPs[0].CGI.CellID != cell.CellID || *out.TRPs[0].PCI != 1 {
		t.Errorf("TRP 1: %+v", out.TRPs[0])
	}
	p := out.TRPs[1].Position
	if out.TRPs[1].ID != 65535 || math.Abs(p.Latitude-52.52) > 1e-7 || math.Abs(p.Longitude-13.405) > 1e-7 || p.Altitude != 35.25 || p.Uncertainty < 0.5 {
		t.Errorf("TRP 2: %+v %+v", out.TRPs[1], p)
	}
}

func TestDecodeUplinkRequestsAndFailures(t *testing.T) {
	v := vectors(t)
	req := parse(t, v["meas_request"]).(*MeasurementRequest)
	if req.LMFMeasurementID != 7 || !reflect.DeepEqual(req.TRPs, []int{1, 2, 3}) || len(req.Quantities) != 2 ||
		*req.Quantities[0].Granularity != 0 || req.Quantities[1].Granularity != nil || !bytes.Equal(req.SRSConfiguration, srsFromVectors(t).SRSConfiguration) {
		t.Errorf("measurement request: %+v", req)
	}
	if f := parse(t, v["meas_failure"]).(*MeasurementFailure); f.LMFMeasurementID != 7 || f.Cause.Value != CauseRadioRequestedItemNotSupported {
		t.Errorf("measurement failure: %+v", f)
	}
	if f := parse(t, v["trp_info_failure"]).(*TRPInformationFailure); f.Cause.Group != CauseRadioNetwork {
		t.Errorf("TRP information failure: %+v", f)
	}
	if a := parse(t, v["pos_activation_aperiodic"]).(*PositioningActivationRequest); !a.SRS.Aperiodic {
		t.Errorf("activation: %+v", a)
	}
	if d := parse(t, v["pos_deactivation"]).(*PositioningDeactivation); !d.ReleaseAll {
		t.Errorf("deactivation: %+v", d)
	}
	r := parse(t, v["trp_info_request_list"]).(*TRPInformationRequest)
	if !reflect.DeepEqual(r.TRPs, []int{1, 300}) || r.Types[0] != trpInfoRoots {
		t.Errorf("TRP information request: %+v", r)
	}
}

func TestMeasurementReportIsAResponse(t *testing.T) {
	in := referenceMeasurementResponse(t)
	in.Report = true
	b, err := in.Encode()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if p.ProcedureCode != ProcMeasurementReport || p.Type != InitiatingMessage {
		t.Fatalf("PDU %s %d", p.Type, p.ProcedureCode)
	}
	out := parse(t, b).(*MeasurementResponse)
	if !out.Report || !reflect.DeepEqual(out.TRPs, in.TRPs) {
		t.Errorf("report: %+v", out)
	}
}

func TestUplinkEncodeRejectsBadValues(t *testing.T) {
	cases := map[string]interface{ Encode() ([]byte, error) }{
		"no types":         &TRPInformationRequest{},
		"TRP ID 0":         &TRPInformationRequest{TRPs: []int{0}, Types: []TRPInformationType{TRPInfoNRPCI}},
		"no TRPs":          &MeasurementRequest{LMFMeasurementID: 1, Quantities: []TRPMeasurementQuantity{{Type: MeasULRTOA}}},
		"no quantities":    &MeasurementRequest{LMFMeasurementID: 1, TRPs: []int{1}},
		"measurement ID 0": &MeasurementAbort{RANMeasurementID: 1},
	}
	for name, m := range cases {
		if _, err := m.Encode(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestUnsupportedTRPInformationType(t *testing.T) {
	// One TRP whose information is a spatial direction alternative (6): its
	// encoding cannot be skipped, so the mandatory IE is not usable.
	b := ieBuilder{}
	b.add(IDTRPInformationListTRPResp, Ignore, func(w *aper.Writer) {
		w.Length(1, 1, maxTRPs)
		w.Bits(0, 2)
		w.Bits(0, 2)
		writeTRPID(w, 1)
		w.Length(1, 1, maxTRPInfoTypes)
		w.Constrained(6, 0, 8)
		w.Bits(0xff, 8)
	})
	raw, err := b.pdu(SuccessfulOutcome, ProcTRPInformationExchange, Reject, 1)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(p); err == nil {
		t.Error("TRP information with a spatial direction alternative decoded")
	}
	r := aper.NewReader(p.IEs[0].Value)
	readTRPInformationList(r)
	if !errors.Is(r.Err(), ErrUnsupportedChoice) {
		t.Errorf("err %v", r.Err())
	}
}

// A real TRP INFORMATION RESPONSE from an OCUDU gNB with DL-PRS: it carries
// a PRS configuration the LMF did not ask for, after the position.
func TestDecodeOCUDUTRPInformationWithPRS(t *testing.T) {
	m := parse(t, vectors(t)["trp_info_response_ocudu_ntn"]).(*TRPInformationResponse)
	if len(m.TRPs) != 1 {
		t.Fatalf("%d TRPs", len(m.TRPs))
	}
	trp := m.TRPs[0]
	if trp.ID != 1 || *trp.PCI != 1 || *trp.ARFCN != 398064 || trp.CGI.NRCellHex() != "0000066C0" {
		t.Errorf("TRP %+v", trp)
	}
	if p := trp.Position; p == nil || math.Abs(p.Latitude-90) > 1e-6 || p.Longitude != 0 || p.Altitude != 0 {
		t.Errorf("position %+v", trp.Position)
	}
	// The DL-PRS of the gNB's leo_nrppa.yml: 160 slots, offset 5, comb 4,
	// 4 symbols, 48 PRBs from PRB 0, sequence 1, symbol 4.
	if len(trp.PRS) != 1 || len(trp.PRS[0].Resources) != 1 {
		t.Fatalf("PRS %+v", trp.PRS)
	}
	s, res := trp.PRS[0], trp.PRS[0].Resources[0]
	if s.PeriodSlots() != 160 || s.SlotOffset != 5 || s.CombSize != 1 || s.Symbols != 1 || s.StartPRB != 0 || s.Bandwidth != 7 || s.SubcarrierSpacing != 0 {
		t.Errorf("PRS resource set %+v", s)
	}
	if res.SequenceID != 1 || res.REOffset != 0 || res.SlotOffset != 0 || res.SymbolOffset != 4 {
		t.Errorf("PRS resource %+v", res)
	}
}

func TestTRPInformationPRSAndSFNRoundTrip(t *testing.T) {
	sfn := uint64(0xe9b6a5c1_80000000)
	in := TRP{ID: 1, PCI: ptrInt(1), SFNInitialisationTime: &sfn, PRS: []PRSResourceSet{{
		ID: 0, Bandwidth: 7, PointA: 397344, CombSize: 1, Periodicity: 10, SlotOffset: 5, Repetition: 2, TimeGap: 1, Symbols: 1, TransmitPower: -3,
		Resources: []PRSResource{{ID: 0, SequenceID: 1, SymbolOffset: 4}, {ID: 1, SequenceID: 2, REOffset: 2, SlotOffset: 1, SymbolOffset: 8}},
	}}}
	b, err := (&TRPInformationResponse{TransactionID: 4, TRPs: []TRP{in}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(p)
	if err != nil {
		t.Fatal(err)
	}
	out := m.(*TRPInformationResponse).TRPs[0]
	if *out.SFNInitialisationTime != sfn || len(out.PRS) != 1 || out.PRS[0].PeriodSlots() != 160 || out.PRS[0].TransmitPower != -3 ||
		out.PRS[0].Repetition != 2 || len(out.PRS[0].Resources) != 2 || out.PRS[0].Resources[1] != in.PRS[0].Resources[1] {
		t.Errorf("%+v", out)
	}
}

func ptrInt(v int) *int { return &v }

// PRS configuration and SSB information are read past exactly: what follows
// them in the TRP and the next TRP still decode.
func TestDecodeTRPInformationSkipsPRSAndSSB(t *testing.T) {
	m := parse(t, vectors(t)["trp_info_response_prs_ssb"]).(*TRPInformationResponse)
	if len(m.TRPs) != 2 || *m.TRPs[0].PCI != 7 || *m.TRPs[0].ARFCN != 630048 || m.TRPs[1].ID != 2 || *m.TRPs[1].PCI != 9 {
		t.Errorf("TRPs %+v", m.TRPs)
	}
}
