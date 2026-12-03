// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package lpp

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"testing"
)

// The vectors are encoded by pycrate from the TS 37.355 ASN.1, see
// tools/lpp-vectors.py.
func vectors(t *testing.T) map[string][]byte {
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
	for k, v := range hexes {
		b, err := hex.DecodeString(v)
		if err != nil {
			t.Fatal(k, err)
		}
		out[k] = b
	}
	return out
}

func p(v int) *int { return &v }

func header(number, seq int, end bool) Message {
	return Message{Transaction: &TransactionID{Initiator: InitiatorLocationServer, Number: number}, EndTransaction: end, SequenceNumber: p(seq)}
}

func expectEncoding(t *testing.T, name string, m Message) {
	t.Helper()
	got, err := Encode(&m)
	if err != nil {
		t.Fatal(name, err)
	}
	if want := vectors(t)[name]; hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Errorf("%s\n got %x\nwant %x", name, got, want)
	}
}

func TestEncodeRequestCapabilities(t *testing.T) {
	m := header(3, 0, false)
	m.Body = &RequestCapabilities{MultiRTT: true}
	expectEncoding(t, "request_capabilities_multi_rtt", m)
}

func TestEncodeRequestLocationInformationNTN(t *testing.T) {
	m := header(5, 2, false)
	m.Body = &RequestLocationInformation{
		Type: LocationMeasurementsRequired, ResponseTime: 8,
		MultiRTT: &MultiRTTRequest{MeasurementInfo: true, MaxPerTRP: 1, Granularity: p(0), NTN: true},
	}
	expectEncoding(t, "request_location_information_multi_rtt_ntn", m)
}

func TestEncodeRequestLocationInformation(t *testing.T) {
	m := header(6, 3, false)
	m.Body = &RequestLocationInformation{
		Type:     LocationMeasurementsRequired,
		MultiRTT: &MultiRTTRequest{AssistanceAvailability: true, Granularity: p(2)},
	}
	expectEncoding(t, "request_location_information_multi_rtt", m)
}

func TestEncodeProvideAssistanceData(t *testing.T) {
	m := header(4, 1, true)
	m.Body = &ProvideAssistanceData{MultiRTT: &DLPRSAssistance{
		ReferenceID: 0,
		Layers: []PRSFrequencyLayer{{
			SCS: 0, Bandwidth: 7, StartPRB: 0, PointA: 397344, CombSize: 1,
			TRPs: []PRSTRP{{
				DLPRSID: 0, PCI: p(1), ARFCN: p(398064),
				Sets: []PRSSet{{
					ID: 0, PeriodSlots: 160, SlotOffset: 5, Symbols: 1, Power: 0,
					Resources: []PRSResourceInfo{{ID: 0, SequenceID: 1, REOffset: 0, SlotOffset: 0, SymbolOffset: 4}},
				}},
			}},
		}},
	}}
	expectEncoding(t, "provide_assistance_data_multi_rtt", m)
}

func TestEncodeAbortAndAck(t *testing.T) {
	m := header(5, 4, true)
	m.Body = &Abort{Cause: p(3)}
	expectEncoding(t, "abort_network", m)
	expectEncoding(t, "ack_only", Message{Ack: &Acknowledgement{Indicator: p(7)}})
}

func TestDecodeProvideCapabilities(t *testing.T) {
	m, err := Decode(vectors(t)["provide_capabilities_multi_rtt"])
	if err != nil {
		t.Fatal(err)
	}
	c, ok := m.Body.(*ProvideCapabilities)
	if !ok || !c.MultiRTT || c.Partial || m.Transaction.Number != 3 || !m.EndTransaction {
		t.Errorf("%+v %+v", m, m.Body)
	}
}

func TestDecodeProvideLocationInformationNTN(t *testing.T) {
	m, err := Decode(vectors(t)["provide_location_information_multi_rtt_ntn"])
	if err != nil {
		t.Fatal(err)
	}
	if m.Ack == nil || !m.Ack.Requested || *m.SequenceNumber != 3 || m.Transaction.Number != 5 {
		t.Errorf("header %+v", m)
	}
	pli := m.Body.(*ProvideLocationInformation)
	if pli.MultiRTT == nil || len(pli.MultiRTT.Elements) != 1 || *pli.MultiRTT.NTAOffset != 0 {
		t.Fatalf("%+v", pli)
	}
	e := pli.MultiRTT.Elements[0]
	if e.DLPRSID != 0 || *e.PCI != 1 || *e.ResourceID != 0 || *e.ResourceSetID != 0 || e.RxTx != (RxTxReport{K: 0, Value: 44993}) {
		t.Errorf("element %+v", e)
	}
	if e.TimeStamp.SFN != 400 || e.TimeStamp.Slot != 5 || e.TimeStamp.SCS != 15 || e.Quality.Metres() != 20 {
		t.Errorf("time stamp %+v quality %+v", e.TimeStamp, e.Quality)
	}
	if e.NTN == nil || *e.NTN != (NTNRxTx{SubframeOffset: 14, DLTimingDrift: -12}) {
		t.Errorf("NTN %+v", e.NTN)
	}
	// The same message re-encoded by the LMF gives the same octets.
	again, err := Encode(m)
	if err != nil || hex.EncodeToString(again) != hex.EncodeToString(vectors(t)["provide_location_information_multi_rtt_ntn"]) {
		t.Errorf("re-encoded %x %v", again, err)
	}
}

// Optional parts the LMF does not use (RSRP, additional paths, additional
// measurements, granularity k2) are read past, and the second TRP decodes.
func TestDecodeProvideLocationInformationTwoTRPs(t *testing.T) {
	m, err := Decode(vectors(t)["provide_location_information_multi_rtt_two_trps"])
	if err != nil {
		t.Fatal(err)
	}
	es := m.Body.(*ProvideLocationInformation).MultiRTT.Elements
	if len(es) != 2 {
		t.Fatalf("%d elements", len(es))
	}
	if es[0].RxTx != (RxTxReport{K: 2, Value: 246300}) || *es[0].RSRP != 80 || es[0].TimeStamp.SFN != 1020 || es[0].NTN != nil {
		t.Errorf("first %+v", es[0])
	}
	if es[1].DLPRSID != 1 || es[1].RxTx.Value != 985030 || es[1].TimeStamp.Slot != 0 || *es[1].NTN != (NTNRxTx{SubframeOffset: 0, DLTimingDrift: 265}) {
		t.Errorf("second %+v", es[1])
	}
}

// Messages the OAI NTN UE sent the LMF in the live test.
func TestDecodeCapturedOAIUE(t *testing.T) {
	m, err := Decode(vectors(t)["oai_ue_provide_capabilities"])
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := m.Body.(*ProvideCapabilities); !ok || !c.MultiRTT || m.Transaction.Number != 1 {
		t.Errorf("%+v %+v", m, m.Body)
	}
	m, err = Decode(vectors(t)["oai_ue_provide_location_information_ntn"])
	if err != nil {
		t.Fatal(err)
	}
	e := m.Body.(*ProvideLocationInformation).MultiRTT.Elements[0]
	if m.Transaction.Number != 18 || e.RxTx != (RxTxReport{K: 0, Value: 1683393}) || e.TimeStamp.SFN != 112 || e.TimeStamp.Slot != 5 ||
		*e.NTN != (NTNRxTx{SubframeOffset: 7, DLTimingDrift: 0}) || e.Quality.Metres() != 20 {
		t.Errorf("%+v", e)
	}
	// 7 ms + (1683393 - 1 - 985024 + 0.5) Tc: a round trip of 7.355 ms.
	rxtx, _ := e.RxTx.Seconds()
	if total := 7e-3 + rxtx; math.Abs(total-7.355e-3) > 1e-6 {
		t.Errorf("UE Rx-Tx %v s", total)
	}
}

func TestDecodeErrors(t *testing.T) {
	m, err := Decode(vectors(t)["provide_location_information_multi_rtt_error"])
	if err != nil {
		t.Fatal(err)
	}
	pli := m.Body.(*ProvideLocationInformation)
	if pli.MultiRTTError == nil || *pli.MultiRTTError.TargetCause != 2 || pli.MultiRTTError.String() != "target device: unableToMeasureAnyTRP" {
		t.Errorf("%+v", pli.MultiRTTError)
	}
	m, err = Decode(vectors(t)["provide_location_information_location_error"])
	if err != nil {
		t.Fatal(err)
	}
	if le := m.Body.(*ProvideLocationInformation).LocationError; le == nil || *le != 1 {
		t.Errorf("location error %v", le)
	}
	m, err = Decode(vectors(t)["abort_network"])
	if err != nil || *m.Body.(*Abort).Cause != 3 {
		t.Errorf("abort %+v %v", m, err)
	}
	m, err = Decode(vectors(t)["ack_only"])
	if err != nil || m.Body != nil || *m.Ack.Indicator != 7 || Name(m.Body) != "acknowledgement" {
		t.Errorf("ack %+v %v", m, err)
	}
}

func TestDecodeTruncated(t *testing.T) {
	b := vectors(t)["provide_location_information_multi_rtt_ntn"]
	for n := 1; n < len(b)-1; n++ {
		if _, err := Decode(b[:n]); err == nil {
			t.Errorf("truncated to %d octets decoded without error", n)
		}
	}
}

func TestRxTxSeconds(t *testing.T) {
	for _, c := range []struct {
		r    RxTxReport
		want float64 // Tc
		ok   bool
	}{
		{RxTxReport{K: 0, Value: 985025}, 0.5, true},  // 0 <= T < 1
		{RxTxReport{K: 0, Value: 985024}, -0.5, true}, // -1 <= T < 0
		{RxTxReport{K: 1, Value: 492513}, 1, true},    // 0 <= T < 2
		{RxTxReport{K: 0, Value: 0}, 0, false},
		{RxTxReport{K: 0, Value: 1970049}, 0, false},
		{RxTxReport{K: -1, Value: 1970049}, 0.25, true}, // 0 <= T < 0.5
	} {
		got, ok := c.r.Seconds()
		if ok != c.ok || math.Abs(got/Tc-c.want) > 1e-9 {
			t.Errorf("%+v: %v Tc %v", c.r, got/Tc, ok)
		}
	}
	for _, s := range []float64{-480e-6, -1e-9, 0, 3.3e-7, 480e-6} {
		got, _ := ReportFor(s, 0).Seconds()
		if math.Abs(got-s) > Tc {
			t.Errorf("%v round trips to %v", s, got)
		}
	}
}

func TestEncodeRejectsBadValues(t *testing.T) {
	m := header(1, 1, false)
	m.Body = &RequestLocationInformation{ResponseTime: 200}
	if _, err := Encode(&m); err == nil {
		t.Error("response time 200 s encoded")
	}
	m.Body = &ProvideAssistanceData{MultiRTT: &DLPRSAssistance{Layers: []PRSFrequencyLayer{{Bandwidth: 7, TRPs: []PRSTRP{{Sets: []PRSSet{{PeriodSlots: 7, Resources: []PRSResourceInfo{{}}}}}}}}}}
	if _, err := Encode(&m); err == nil {
		t.Error("periodicity of 7 slots encoded")
	}
	m.Body = &RequestAssistanceData{}
	if _, err := Encode(&m); !errors.Is(err, ErrUnsupported) {
		t.Errorf("err %v", err)
	}
}
