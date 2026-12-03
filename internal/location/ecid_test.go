// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package location

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/amf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrppa"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
)

const ecidConfigYAML = `
nfInstanceId: 6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42
nrfUri: http://nrf:8081
sbi: {registerAddress: 127.0.0.1}
plmnList: [{mcc: "001", mnc: "01"}]
positioning: {maxResponseSeconds: 5, ecid: {shadowingDb: 6}}
cells:
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "000066c00", latitude: 52.52, longitude: 13.405, radius: 800, pci: 1, arfcn: 368500, ssbPowerDbm: 18}
`

type resolver struct{ root string }

func (r resolver) AmfApiRoot(context.Context, string) (string, error) { return r.root, nil }
func (resolver) ForgetAmf(string)                                     {}

// gnb answers an E-CID request; nil sends nothing.
type gnb func(req *nrppa.ECIDInitiationRequest) [][]byte

// fakeAmf receives N1N2MessageTransfer from the LMF and, like the AMF and
// the gNB together, answers NRPPa with N2InfoNotify to the LMF callback.
type fakeAmf struct {
	t        *testing.T
	lmfURL   string
	answer   gnb
	mu       sync.Mutex
	requests []*nrppa.PDU
	notified chan struct{}
}

func (f *fakeAmf) seen() []*nrppa.PDU {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*nrppa.PDU(nil), f.requests...)
}

func (f *fakeAmf) handler(w http.ResponseWriter, r *http.Request) {
	msg, problem := sbi.ReadMessage(r)
	if problem != nil {
		f.t.Errorf("AMF: %v", problem)
		return
	}
	var data models.N1N2MessageTransferReqData
	if err := json.Unmarshal(msg.JSON, &data); err != nil {
		f.t.Error(err)
		return
	}
	raw, _ := msg.Binary(data.N2InfoContainer.NrppaInfo.NrppaPdu.NgapData.ContentId)
	pdu, err := nrppa.Decode(raw)
	if err != nil {
		f.t.Errorf("AMF got undecodable NRPPa: %v", err)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, pdu)
	f.mu.Unlock()
	w.Header().Set("Content-Type", sbi.ContentJSON)
	if _, err = w.Write([]byte(`{"cause":"N1_N2_TRANSFER_INITIATED"}`)); err != nil {
		f.t.Error(err)
	}
	m, err := nrppa.Parse(pdu)
	req, isRequest := m.(*nrppa.ECIDInitiationRequest)
	if err != nil || !isRequest {
		select {
		case f.notified <- struct{}{}:
		default:
		}
		return
	}
	// In order, as the AMF delivers the notifications of one UE.
	answers := f.answer(req)
	go func() {
		for _, answer := range answers {
			f.notify(data.GetLcsCorrelationId(), answer)
		}
	}()
}

func (f *fakeAmf) notify(correlationID string, pdu []byte) {
	root := `{"n2NotifySubscriptionId":"` + correlationID + `","lcsCorrelationId":"` + correlationID + `",` +
		`"n2InfoContainer":{"n2InformationClass":"NRPPa","nrppaInfo":{"nfId":"6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42",` +
		`"nrppaPdu":{"ngapIeType":"NRPPA_PDU","ngapData":{"contentId":"n2"}}}}}`
	body, contentType, err := sbi.EncodeMultipart([]byte(root), sbi.Part{ContentID: "n2", ContentType: sbi.ContentNGAP, Data: pdu})
	if err != nil {
		f.t.Error(err)
		return
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, f.lmfURL+nrf.N2NotifyPath, bytes.NewReader(body))
	if err != nil {
		f.t.Error(err)
		return
	}
	req.Header.Set("Content-Type", contentType)
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Error(err)
		return
	}
	if err := rsp.Body.Close(); err != nil {
		f.t.Error(err)
	}
	if rsp.StatusCode != http.StatusNoContent {
		f.t.Errorf("LMF answered N2InfoNotify with %d", rsp.StatusCode)
	}
}

func newECIDService(t *testing.T, answer gnb) (*Service, *httptest.Server, *fakeAmf) {
	t.Helper()
	c, err := config.Parse([]byte(ecidConfigYAML))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAmf{t: t, answer: answer, notified: make(chan struct{}, 4)}
	amfServer := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(amfServer.Close)
	client := amf.NewClient(amfServer.Client(), resolver{root: amfServer.URL}, c.NfInstanceID)
	s := NewService(c, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	s.Routes(mux)
	lmf := httptest.NewServer(mux)
	t.Cleanup(lmf.Close)
	f.lmfURL = lmf.URL
	return s, lmf, f
}

func plmn(t *testing.T) nrppa.PLMN {
	t.Helper()
	p, err := nrppa.NewPLMN("001", "01")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// response is a gNB answer with the serving cell SS-RSRP report value 60
// (-96.5 dBm).
func response(t *testing.T, req *nrppa.ECIDInitiationRequest) []byte {
	t.Helper()
	v := 60
	m := &nrppa.ECIDInitiationResponse{
		TransactionID: req.TransactionID, LMFMeasurementID: req.LMFMeasurementID, RANMeasurementID: 1,
		Result: &nrppa.ECIDResult{
			ServingCell: nrppa.CGI{PLMN: plmn(t), CellID: 0x000066C00},
			TAC:         [3]byte{0, 0, 1},
			Measured: []nrppa.MeasuredResult{{Quantity: nrppa.QuantitySSRSRP, Cells: []nrppa.CellMeasurement{
				{PCI: 1, ARFCN: 368500, Value: &v},
			}}},
		},
	}
	pdu, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return pdu
}

func ecidInput(t *testing.T, hAccuracy float32, mutate func(*models.InputData)) []byte {
	t.Helper()
	return inputJSON(t, func(in *models.InputData) {
		in.SetLocationQoS(models.LocationQoS{HAccuracy: &hAccuracy})
		if mutate != nil {
			mutate(in)
		}
	})
}

func methods(body map[string]any) []string {
	var out []string
	for _, m := range body["positioningDataList"].([]any) {
		entry := m.(map[string]any)
		out = append(out, entry["method"].(string)+"/"+entry["usage"].(string))
	}
	return out
}

func TestECIDSuccessGivesArc(t *testing.T) {
	_, srv, f := newECIDService(t, func(req *nrppa.ECIDInitiationRequest) [][]byte {
		return [][]byte{response(t, req)}
	})
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 100, nil))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	if got := methods(body); len(got) != 1 || got[0] != "NR_ECID/SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION" {
		t.Fatalf("methods %v", got)
	}
	// RSRP -96.5 dBm, SSB 18 dBm: 108 m, band 72 m to 160 m, quantized.
	if get(body, "locationEstimate", "shape") != "ELLIPSOID_ARC" || get(body, "locationEstimate", "innerRadius") != 70.0 ||
		get(body, "locationEstimate", "includedAngle") != 360.0 || get(body, "locationEstimate", "confidence") != 68.0 {
		t.Fatalf("estimate %v", body["locationEstimate"])
	}
	if body["accuracyFulfilmentIndicator"] != "REQUESTED_ACCURACY_NOT_FULFILLED" || get(body, "ncgi", "nrCellId") != servingCellID {
		t.Fatalf("body %v", body)
	}
	requests := f.seen()
	if len(requests) != 1 {
		t.Fatalf("%d NRPPa PDUs sent", len(requests))
	}
	m, err := nrppa.Parse(requests[0])
	if err != nil {
		t.Fatal(err)
	}
	req := m.(*nrppa.ECIDInitiationRequest)
	if req.Periodic || len(req.Quantities) != 2 || req.Quantities[0] != nrppa.QuantityCellID || req.Quantities[1] != nrppa.QuantityRSRP {
		t.Fatalf("request %+v", req)
	}
}

// A consumer without arc support gets the outer circle.
func TestECIDCircleWithoutArcSupport(t *testing.T) {
	_, srv, _ := newECIDService(t, func(req *nrppa.ECIDInitiationRequest) [][]byte { return [][]byte{response(t, req)} })
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 200, func(in *models.InputData) {
		in.SupportedGADShapes = []models.SupportedGADShapes{models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_CIRCLE}
	}))
	if status != http.StatusOK || get(body, "locationEstimate", "shape") != shapeCircle ||
		body["accuracyFulfilmentIndicator"] != accuracyFulfilled {
		t.Fatalf("%d %v", status, body)
	}
}

func TestECIDFailureFallsBackToCellID(t *testing.T) {
	_, srv, _ := newECIDService(t, func(req *nrppa.ECIDInitiationRequest) [][]byte {
		m := &nrppa.ECIDInitiationFailure{
			TransactionID: req.TransactionID, LMFMeasurementID: req.LMFMeasurementID,
			Cause: nrppa.Cause{Group: nrppa.CauseRadioNetwork, Value: nrppa.CauseRadioRequestedItemNotSupported},
		}
		pdu, err := m.Encode()
		if err != nil {
			t.Error(err)
		}
		return [][]byte{pdu}
	})
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 100, nil))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	got := methods(body)
	if len(got) != 2 || got[0] != "NR_ECID/UNSUCCESS" || got[1] != cellIDUsed ||
		get(body, "locationEstimate", "shape") != shapeCircle {
		t.Fatalf("methods %v estimate %v", got, body["locationEstimate"])
	}
}

func TestECIDTimeoutFallsBackToCellID(t *testing.T) {
	_, srv, _ := newECIDService(t, func(*nrppa.ECIDInitiationRequest) [][]byte { return nil })
	start := time.Now()
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 100, func(in *models.InputData) {
		maxResp := int32(2)
		in.MaxRespTime = &maxResp
	}))
	if status != http.StatusOK || methods(body)[0] != "NR_ECID/UNSUCCESS" {
		t.Fatalf("%d %v", status, body)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("answered after %v, beyond the maximum response time", elapsed)
	}
}

// An undecodable PDU gets an ERROR INDICATION (TS 38.413 clause 10.2) and
// the procedure goes on with the real answer.
func TestECIDTransferSyntaxErrorIsIndicated(t *testing.T) {
	_, srv, f := newECIDService(t, func(req *nrppa.ECIDInitiationRequest) [][]byte {
		return [][]byte{{0x00, 0x02}, response(t, req)}
	})
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 100, nil))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	select {
	case <-f.notified:
	case <-time.After(5 * time.Second):
		t.Fatal("no error indication sent")
	}
	var indication *nrppa.ErrorIndication
	for _, p := range f.seen() {
		if m, err := nrppa.Parse(p); err == nil {
			if e, ok := m.(*nrppa.ErrorIndication); ok {
				indication = e
			}
		}
	}
	if indication == nil || indication.Cause.String() != "protocol:transfer-syntax-error" {
		t.Fatalf("error indication %+v", indication)
	}
}

// Cell ID already meets the accuracy, or the consumer wants no delay: no
// E-CID is started.
func TestECIDNotUsedWhenCellIDIsEnough(t *testing.T) {
	_, srv, f := newECIDService(t, func(req *nrppa.ECIDInitiationRequest) [][]byte { return [][]byte{response(t, req)} })
	noDelay := models.RESPONSETIME_NO_DELAY
	for _, in := range [][]byte{
		ecidInput(t, 1000, nil),
		inputJSON(t, nil),
		ecidInput(t, 10, func(in *models.InputData) { in.LocationQoS.ResponseTime = &noDelay }),
	} {
		status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, in)
		if status != http.StatusOK || len(methods(body)) != 1 || methods(body)[0] != cellIDUsed {
			t.Fatalf("%d %v", status, body)
		}
	}
	if n := len(f.seen()); n != 0 {
		t.Fatalf("%d NRPPa PDUs sent", n)
	}
}

func TestECIDCancelled(t *testing.T) {
	s, srv, _ := newECIDService(t, func(*nrppa.ECIDInitiationRequest) [][]byte { return nil })
	result := make(chan map[string]any, 1)
	go func() {
		_, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 100, nil))
		result <- body
	}()
	waitFor(t, func() bool { return s.Sessions().Get("corr-1") != nil })
	time.Sleep(100 * time.Millisecond)
	raw, err := json.Marshal(cancelLocData{HgmlcCallBackURI: "http://gmlc/cb", LdrReference: "l", LcsCorrelationID: "corr-1"})
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := post(t, srv.URL+CancelLocationPath, sbi.ContentJSON, raw); status != http.StatusNoContent {
		t.Fatalf("cancel %d", status)
	}
	select {
	case body := <-result:
		if body["detail"] != "location cancelled" {
			t.Fatalf("%v", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not cancelled")
	}
}
