// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrppa

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"testing"
)

// The vectors are encoded by pycrate from the TS 38.455 Rel-18 ASN.1, an
// encoder independent of this package (tools/nrppa-vectors.py).
func vectors(t testing.TB) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var hexes map[string]string
	if err := json.Unmarshal(raw, &hexes); err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for name, h := range hexes {
		b, err := hex.DecodeString(h)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = b
	}
	return out
}

func equalHex(t *testing.T, name string, got, want []byte) {
	t.Helper()
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Errorf("%s:\n got %x\nwant %x", name, got, want)
	}
}

func TestEncodeMatchesReference(t *testing.T) {
	v := vectors(t)
	cases := map[string]interface{ Encode() ([]byte, error) }{
		"ecid_request_on_demand": &ECIDInitiationRequest{
			TransactionID: 1, LMFMeasurementID: 1, Quantities: []MeasurementQuantity{QuantityCellID, QuantityRSRP},
		},
		// Measurement ID 200 and the quantities are extension values.
		"ecid_request_periodic": &ECIDInitiationRequest{
			TransactionID: 32767, LMFMeasurementID: 200, Periodic: true, Periodicity: PeriodicityMin1,
			Quantities: []MeasurementQuantity{QuantitySSRSRP, QuantityTimingAdvanceNR},
		},
		"ecid_termination": &ECIDTermination{TransactionID: 6, LMFMeasurementID: 2, RANMeasurementID: 5},
		"error_indication": &ErrorIndication{TransactionID: 7, Cause: &Cause{Group: CauseProtocol, Value: CauseProtoAbstractSyntaxErrorReject}},
	}
	for name, m := range cases {
		got, err := m.Encode()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		equalHex(t, name, got, v[name])
	}
}

// Every reference PDU decodes and encodes back to the same octets.
func TestPDURoundTrip(t *testing.T) {
	for name, b := range vectors(t) {
		p, err := Decode(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := p.Encode()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		equalHex(t, name, got, b)
		if _, err := Parse(p); err != nil {
			t.Errorf("%s: parse: %v", name, err)
		}
	}
}

func parse(t *testing.T, b []byte) any {
	t.Helper()
	p, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDecodeResponse(t *testing.T) {
	m := parse(t, vectors(t)["ecid_response"]).(*ECIDInitiationResponse)
	if m.TransactionID != 1 || m.LMFMeasurementID != 1 || m.RANMeasurementID != 3 || m.CellPortionID == nil || *m.CellPortionID != 4000 {
		t.Fatalf("header %+v", m)
	}
	res := m.Result
	if res.ServingCell.PLMN.MCC() != "001" || res.ServingCell.PLMN.MNC() != "01" || res.ServingCell.NRCellHex() != servingCellHex ||
		res.ServingCell.EUTRA || res.TAC != [3]byte{0, 0, 1} {
		t.Fatalf("serving cell %+v TAC %x", res.ServingCell, res.TAC)
	}
	ap := res.AccessPoint
	lat, lon := ap.Degrees()
	if ap.South || ap.Latitude != 4900000 || ap.Longitude != 609000 || ap.Altitude != 40 || ap.Confidence != 68 ||
		math.Abs(lat-52.5714) > 1e-3 || math.Abs(lon-13.0678) > 1e-3 {
		t.Fatalf("access point %+v (%f, %f)", ap, lat, lon)
	}
	if len(res.Measured) != 5 {
		t.Fatalf("%d measured results", len(res.Measured))
	}
	ss := res.Measured[0]
	if ss.Quantity != QuantitySSRSRP || len(ss.Cells) != 2 {
		t.Fatalf("SS-RSRP %+v", ss)
	}
	c := ss.Cells[0]
	if c.PCI != 1 || c.ARFCN != 368500 || c.CGI == nil || c.CGI.NRCellHex() != servingCellHex || *c.Value != 60 || c.PerBeam[0] != 58 {
		t.Fatalf("cell 0 %+v", c)
	}
	if ss.Cells[1].PCI != 2 || ss.Cells[1].CGI != nil || *ss.Cells[1].Value != 41 || ss.Cells[1].PerBeam != nil {
		t.Fatalf("cell 1 %+v", ss.Cells[1])
	}
	csi := res.Measured[1]
	if csi.Quantity != QuantityCSIRSRP || *csi.Cells[0].Value != 70 || csi.Cells[0].PerBeam[95] != 71 {
		t.Fatalf("CSI-RSRP %+v", csi)
	}
	if res.Measured[2].Quantity != QuantityTimingAdvanceNR || res.Measured[2].Value != 1234 {
		t.Fatalf("NR-TADV %+v", res.Measured[2])
	}
	eutra := res.Measured[3]
	if eutra.Quantity != QuantityRSRP || eutra.Cells[0].PCI != 7 || eutra.Cells[0].ARFCN != 3350 || *eutra.Cells[0].Value != 50 {
		t.Fatalf("E-UTRA RSRP %+v", eutra)
	}
	if res.Measured[4].Quantity != QuantityTimingAdvanceType1 || res.Measured[4].Value != 77 {
		t.Fatalf("TA type 1 %+v", res.Measured[4])
	}
}

func TestDecodeOtherMessages(t *testing.T) {
	v := vectors(t)
	req := parse(t, v["ecid_request_periodic"]).(*ECIDInitiationRequest)
	if req.LMFMeasurementID != 200 || !req.Periodic || req.Periodicity != PeriodicityMin1 ||
		len(req.Quantities) != 2 || req.Quantities[0] != QuantitySSRSRP || req.Quantities[1] != QuantityTimingAdvanceNR {
		t.Fatalf("periodic request %+v", req)
	}
	term := parse(t, v["ecid_termination"]).(*ECIDTermination)
	if term.LMFMeasurementID != 2 || term.RANMeasurementID != 5 {
		t.Fatalf("termination %+v", term)
	}
	f := parse(t, v["ecid_failure"]).(*ECIDInitiationFailure)
	if f.LMFMeasurementID != 1 || f.Cause.String() != "radioNetwork:requested-item-not-supported" {
		t.Fatalf("failure %+v %s", f, f.Cause)
	}
	f = parse(t, v["ecid_failure_ext_cause"]).(*ECIDInitiationFailure)
	if f.LMFMeasurementID != 15 || f.Cause.String() != "radioNetwork:serving-NG-RAN-node-changed" {
		t.Fatalf("extension cause %s", f.Cause)
	}
	ind := parse(t, v["ecid_failure_indication"]).(*ECIDFailureIndication)
	if ind.RANMeasurementID != 5 || ind.Cause.String() != "protocol:message-not-compatible-with-receiver-state" {
		t.Fatalf("failure indication %+v", ind)
	}
	report := parse(t, v["ecid_report"]).(*ECIDReport)
	if report.RANMeasurementID != 5 || report.Result.AccessPoint != nil || len(report.Result.Measured) != 1 {
		t.Fatalf("report %+v", report)
	}
	e := parse(t, v["error_indication"]).(*ErrorIndication)
	if e.Cause == nil || e.Cause.String() != "protocol:abstract-syntax-error-reject" {
		t.Fatalf("error indication %+v", e)
	}
}

// TS 38.455 clause 10.3.4.1: an unknown IE is ignored or rejected as its
// criticality says; a missing mandatory IE is an error.
func TestCriticalityHandling(t *testing.T) {
	base, err := Decode(vectors(t)["ecid_response"])
	if err != nil {
		t.Fatal(err)
	}
	withIE := func(ie IE) *PDU {
		p := *base
		p.IEs = append(append([]IE(nil), base.IEs...), ie)
		return &p
	}
	if _, err = Parse(withIE(IE{ID: 999, Criticality: Ignore, Value: []byte{0xff}})); err != nil {
		t.Fatalf("unknown ignore IE: %v", err)
	}
	_, err = Parse(withIE(IE{ID: 999, Criticality: Reject, Value: []byte{0}}))
	var ieErr *IEError
	if !errors.As(err, &ieErr) || ieErr.ID != 999 || ieErr.Missing {
		t.Fatalf("unknown reject IE: %v", err)
	}
	missing := *base
	missing.IEs = base.IEs[1:]
	if _, err = Parse(&missing); !errors.As(err, &ieErr) || ieErr.ID != IDLMFUEMeasurementID || !ieErr.Missing {
		t.Fatalf("missing LMF measurement ID: %v", err)
	}
	// A broken optional IE with criticality ignore loses only itself.
	broken := *base
	broken.IEs = append([]IE(nil), base.IEs...)
	broken.IEs[2] = IE{ID: IDECIDMeasurementResult, Criticality: Ignore, Value: []byte{0x80}}
	m, err := Parse(&broken)
	if err != nil || m.(*ECIDInitiationResponse).Result != nil {
		t.Fatalf("broken ignore IE: %v %+v", err, m)
	}
}

func TestDecodeRejectsDamagedInput(t *testing.T) {
	b := vectors(t)["ecid_response"]
	for n := range len(b) {
		p, err := Decode(b[:n])
		if err == nil {
			if _, err = Parse(p); err == nil {
				t.Fatalf("truncated to %d octets: accepted", n)
			}
		}
	}
	if _, err := Decode([]byte{0x80}); err == nil {
		t.Fatal("PDU type extension accepted")
	}
}

func TestEncodeRejectsBadValues(t *testing.T) {
	bad := []interface{ Encode() ([]byte, error) }{
		&ECIDInitiationRequest{TransactionID: 1, LMFMeasurementID: 0, Quantities: []MeasurementQuantity{QuantityRSRP}},
		&ECIDInitiationRequest{TransactionID: 1, LMFMeasurementID: 257, Quantities: []MeasurementQuantity{QuantityRSRP}},
		&ECIDInitiationRequest{TransactionID: 1, LMFMeasurementID: 1},
		&ECIDInitiationRequest{TransactionID: 32768, LMFMeasurementID: 1, Quantities: []MeasurementQuantity{QuantityRSRP}},
	}
	for i, m := range bad {
		if _, err := m.Encode(); err == nil {
			t.Errorf("case %d encoded", i)
		}
	}
}

func TestPLMN(t *testing.T) {
	for _, c := range []struct{ mcc, mnc, hex string }{{"001", "01", "00f110"}, {"310", "410", "130014"}, {"208", "93", "02f839"}} {
		p, err := NewPLMN(c.mcc, c.mnc)
		if err != nil || hex.EncodeToString(p[:]) != c.hex || p.MCC() != c.mcc || p.MNC() != c.mnc {
			t.Errorf("%s-%s: %x %v (%s-%s)", c.mcc, c.mnc, p, err, p.MCC(), p.MNC())
		}
	}
	if _, err := NewPLMN("0a1", "01"); err == nil {
		t.Error("letter accepted")
	}
}

func FuzzDecode(f *testing.F) {
	for _, b := range vectors(f) {
		f.Add(b)
	}
	f.Fuzz(func(_ *testing.T, b []byte) {
		p, err := Decode(b)
		if err != nil {
			return
		}
		_, _ = Parse(p) //nolint:errcheck // only panics matter here
	})
}

// The gNB side encoders reproduce the reference PDUs from their decoded
// form.
func TestGnbEncodersMatchReference(t *testing.T) {
	v := vectors(t)
	for _, name := range []string{"ecid_response", "ecid_failure", "ecid_failure_ext_cause", "ecid_failure_indication", "ecid_report"} {
		m := parse(t, v[name])
		got, err := m.(interface{ Encode() ([]byte, error) }).Encode()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		equalHex(t, name, got, v[name])
	}
}

func TestErrorIndicationWithDiagnostics(t *testing.T) {
	p := &PDU{Type: SuccessfulOutcome, ProcedureCode: ProcECIDMeasurementInitiation, Criticality: Reject, TransactionID: 1}
	m := &ErrorIndication{
		TransactionID: 1,
		Cause:         &Cause{Group: CauseProtocol, Value: CauseProtoAbstractSyntaxErrorIgnore},
		Diagnostics:   DiagnosticsFor(p, []IEDiagnostic{{Criticality: Notify, ID: 999}, {Criticality: Notify, ID: 7, Missing: true}}),
	}
	got, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	equalHex(t, "error_indication_diagnostics", got, vectors(t)["error_indication_diagnostics"])
}

// An unknown IE with criticality notify is reported, not fatal.
func TestNotifyIEsAreReported(t *testing.T) {
	p, err := Decode(vectors(t)["ecid_failure"])
	if err != nil {
		t.Fatal(err)
	}
	p.IEs = append(p.IEs, IE{ID: 999, Criticality: Notify, Value: []byte{0}})
	m, notify, err := ParseWithDiagnostics(p)
	if err != nil || m == nil || len(notify) != 1 || notify[0].ID != 999 || notify[0].Missing {
		t.Fatalf("%v %+v %v", m, notify, err)
	}
}
