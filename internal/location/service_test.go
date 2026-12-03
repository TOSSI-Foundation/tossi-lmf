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
	"testing"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
)

const (
	servingCellID     = "000066C00"
	accuracyFulfilled = "REQUESTED_ACCURACY_FULFILLED"
	cellIDUsed        = "CELLID/SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION"
	shapeCircle       = "POINT_UNCERTAINTY_CIRCLE"
)

const testConfigYAML = `
nfInstanceId: 6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42
nrfUri: http://nrf:8081
sbi: {registerAddress: 127.0.0.1}
plmnList: [{mcc: "001", mnc: "01"}]
positioning: {maxResponseSeconds: 5}
cells:
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "000066c00", latitude: 52.52, longitude: 13.405, radius: 300}
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "000066c01", latitude: 52.53, longitude: 13.41, radius: 50, altitude: 40, altitudeUncertainty: 10}
`

func newTestService(t *testing.T) (*Service, *httptest.Server) {
	t.Helper()
	c, err := config.Parse([]byte(testConfigYAML))
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(c, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	s.Routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return s, srv
}

func post(t *testing.T, url, contentType string, body []byte) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rsp.Body.Close() }()
	raw, err := io.ReadAll(rsp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("answer %s: %v", raw, err)
		}
		want := sbi.ContentJSON
		if rsp.StatusCode >= 300 {
			want = sbi.ContentProblemJSON
		}
		if rsp.Header.Get("Content-Type") != want {
			t.Fatalf("content type %q for %d", rsp.Header.Get("Content-Type"), rsp.StatusCode)
		}
	}
	return rsp.StatusCode, out
}

func inputJSON(t *testing.T, mutate func(*models.InputData)) []byte {
	t.Helper()
	in := models.InputData{}
	in.SetCorrelationID("corr-1")
	in.SetAmfId("amf-1")
	in.SetSupi("imsi-001010000000001")
	in.SetNcgi(models.Ncgi{PlmnId: models.PlmnId{Mcc: "001", Mnc: "01"}, NrCellId: servingCellID})
	if mutate != nil {
		mutate(&in)
	}
	raw, err := sbi.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func get(m map[string]any, path ...string) any {
	var v any = m
	for _, p := range path {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = mm[p]
	}
	return v
}

func TestDetermineLocationCellID(t *testing.T) {
	s, srv := newTestService(t)
	hAccuracy := float32(500)
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, inputJSON(t, func(in *models.InputData) {
		in.SetLocationQoS(models.LocationQoS{HAccuracy: &hAccuracy})
	}))
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	if get(body, "locationEstimate", "shape") != shapeCircle ||
		get(body, "locationEstimate", "point", "lat") != 52.52 || get(body, "locationEstimate", "point", "lon") != 13.405 {
		t.Fatalf("estimate %v", body["locationEstimate"])
	}
	if u, _ := get(body, "locationEstimate", "uncertainty").(float64); u < 300 || u > 331 {
		t.Fatalf("uncertainty %v", u)
	}
	method := body["positioningDataList"].([]any)[0].(map[string]any)
	if method["method"] != "CELLID" || method["mode"] != "CONVENTIONAL" || method["usage"] != "SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION" {
		t.Fatalf("method %v", method)
	}
	if body["accuracyFulfilmentIndicator"] != accuracyFulfilled || get(body, "ncgi", "nrCellId") != servingCellID {
		t.Fatalf("body %v", body)
	}
	if _, err := time.Parse(time.RFC3339, body["timestampOfLocationEstimate"].(string)); err != nil {
		t.Fatal(err)
	}
	if _, present := body["ueAreaInd"]; present {
		t.Fatal("ueAreaInd sent although not requested")
	}
	if s.Sessions().Len() != 0 {
		t.Fatal("session left open")
	}
}

func TestDetermineLocationAccuracyAndVertical(t *testing.T) {
	_, srv := newTestService(t)
	hAccuracy, vAccuracy := float32(20), float32(15)
	vertical := true
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, inputJSON(t, func(in *models.InputData) {
		in.Ncgi.NrCellId = "000066c01"
		in.SetLocationQoS(models.LocationQoS{HAccuracy: &hAccuracy, VAccuracy: &vAccuracy, VerticalRequested: &vertical})
	}))
	if status != http.StatusOK {
		t.Fatalf("status %d %v", status, body)
	}
	if get(body, "locationEstimate", "shape") != "POINT_ALTITUDE_UNCERTAINTY" || get(body, "locationEstimate", "altitude") != 40.0 || body["altitude"] != 40.0 {
		t.Fatalf("estimate %v", body)
	}
	// 50 m radius does not meet 20 m.
	if body["accuracyFulfilmentIndicator"] != "REQUESTED_ACCURACY_NOT_FULFILLED" {
		t.Fatalf("indicator %v", body["accuracyFulfilmentIndicator"])
	}
}

func TestDetermineLocationErrors(t *testing.T) {
	_, srv := newTestService(t)
	periodic := models.LDRTYPE_PERIODIC
	assistance := models.UELOCATIONSERVICEIND_LOCATION_ASSISTANCE_DATA
	cases := []struct {
		name   string
		mutate func(*models.InputData)
		status int
		cause  string
	}{
		{"no cell", func(in *models.InputData) { in.Ncgi = nil }, 500, CausePositioningFailed},
		{"unknown cell", func(in *models.InputData) { in.Ncgi.NrCellId = "000000001" }, 500, CausePositioningFailed},
		{"deferred", func(in *models.InputData) { in.LdrType = &periodic }, 501, CauseUnsupportedEventType},
		{"assistance data", func(in *models.InputData) { in.UeLocationServiceInd = &assistance }, 403, CauseUnspecified},
		{"no shape", func(in *models.InputData) {
			in.SupportedGADShapes = []models.SupportedGADShapes{models.SUPPORTEDGADSHAPES_POLYGON}
		}, 500, CausePositioningFailed},
	}
	for _, c := range cases {
		status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, inputJSON(t, c.mutate))
		if status != c.status || body["cause"] != c.cause || body["status"] != float64(c.status) {
			t.Errorf("%s: %d %v", c.name, status, body)
		}
	}
	if status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, []byte(`{"supi":`)); status != 400 || body["cause"] != "INVALID_MSG_FORMAT" {
		t.Errorf("bad JSON: %d %v", status, body)
	}
	if status, _ := post(t, srv.URL+DetermineLocation, "text/plain", []byte(`{}`)); status != 415 {
		t.Errorf("text/plain: %d", status)
	}
}

func TestCancelLocation(t *testing.T) {
	s, srv := newTestService(t)
	cancelBody := func(correlationID string) []byte {
		raw, err := json.Marshal(cancelLocData{HgmlcCallBackURI: "http://gmlc/cb", LdrReference: "ldr-1", LcsCorrelationID: correlationID})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if status, body := post(t, srv.URL+CancelLocationPath, sbi.ContentJSON, []byte(`{"ldrReference":"x"}`)); status != 400 || body["cause"] != "MANDATORY_IE_MISSING" {
		t.Fatalf("missing hgmlcCallBackURI: %d %v", status, body)
	}
	if status, body := post(t, srv.URL+CancelLocationPath, sbi.ContentJSON, cancelBody("")); status != 403 || body["cause"] != CauseLocationSessionUnknown {
		t.Fatalf("unknown: %d %v", status, body)
	}

	// A request scheduled in the future keeps its session open until it is
	// cancelled (5GS to EPS mobility, TS 29.572 clause 5.2.2.4.2).
	result := make(chan map[string]any, 1)
	go func() {
		_, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, inputJSON(t, func(in *models.InputData) {
			in.SetScheduledLocTime(time.Now().Add(time.Minute))
		}))
		result <- body
	}()
	waitFor(t, func() bool { return s.Sessions().Get("corr-1") != nil })
	if status, body := post(t, srv.URL+CancelLocationPath, sbi.ContentJSON, cancelBody("corr-1")); status != 204 || body != nil {
		t.Fatalf("cancel: %d %v", status, body)
	}
	select {
	case body := <-result:
		if body["cause"] != CausePositioningFailed || body["detail"] != "location cancelled" {
			t.Fatalf("DetermineLocation after cancel: %v", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("DetermineLocation did not end")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestN1NotifyDeliversLppToSession(t *testing.T) {
	s, srv := newTestService(t)
	session, err := s.Sessions().Open(context.Background(), "corr-n1", "amf-1", "imsi-001010000000001")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Sessions().Close(session)

	notify := func(correlationID, class string) (int, map[string]any) {
		root := []byte(`{"n1MessageContainer":{"n1MessageClass":"` + class + `","n1MessageContent":{"contentId":"binaryDataN1Message"}},"lcsCorrelationId":"` + correlationID + `"}`)
		body, contentType, err := sbi.EncodeMultipart(root, sbi.Part{ContentID: "binaryDataN1Message", ContentType: sbi.ContentNAS, Data: []byte{0x92, 0x01}})
		if err != nil {
			t.Fatal(err)
		}
		return post(t, srv.URL+nrf.N1NotifyPath, contentType, body)
	}
	if status, body := notify("corr-n1", "LPP"); status != 204 {
		t.Fatalf("status %d %v", status, body)
	}
	select {
	case lpp := <-session.Lpp():
		if !bytes.Equal(lpp, []byte{0x92, 0x01}) {
			t.Fatalf("lpp %x", lpp)
		}
	default:
		t.Fatal("LPP not delivered")
	}
	if status, body := notify("corr-unknown", "LPP"); status != 404 || body["cause"] != "CONTEXT_NOT_FOUND" {
		t.Fatalf("unknown session: %d %v", status, body)
	}
	if status, _ := notify("corr-n1", "SM"); status != 400 {
		t.Fatalf("SM class: %d", status)
	}
}

func TestN2NotifyRoutesUeAndNonUeNrppa(t *testing.T) {
	s, srv := newTestService(t)
	session, err := s.Sessions().Open(context.Background(), "corr-n2", "amf-1", "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Sessions().Close(session)
	if session.UeContextID() != "corr-n2" {
		t.Fatalf("ueContextId %q", session.UeContextID())
	}
	var nonUe []Nrppa
	s.NonUeNrppa = func(n Nrppa) { nonUe = append(nonUe, n) }

	notify := func(correlation string, pdu []byte) int {
		root := `{"n2NotifySubscriptionId":"sub-1","n2InfoContainer":{"n2InformationClass":"NRPPa","nrppaInfo":{"nfId":"6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42","nrppaPdu":{"ngapIeType":"NRPPA_PDU","ngapData":{"contentId":"n2"}}}},` +
			`"ranNodeId":{"plmnId":{"mcc":"001","mnc":"01"},"gNbId":{"bitLength":22,"gNBValue":"000001"}}` + correlation + `}`
		body, contentType, err := sbi.EncodeMultipart([]byte(root), sbi.Part{ContentID: "n2", ContentType: sbi.ContentNGAP, Data: pdu})
		if err != nil {
			t.Fatal(err)
		}
		status, _ := post(t, srv.URL+nrf.N2NotifyPath, contentType, body)
		return status
	}
	if status := notify(`,"lcsCorrelationId":"corr-n2"`, []byte{0x00, 0x04}); status != 204 {
		t.Fatalf("UE associated: %d", status)
	}
	select {
	case n := <-session.Nrppa():
		if !bytes.Equal(n.PDU, []byte{0x00, 0x04}) || n.RanNode == nil || n.RanNode.GetGNbId().GNBValue != "000001" {
			t.Fatalf("nrppa %+v", n)
		}
	default:
		t.Fatal("NRPPa not delivered")
	}
	if status := notify("", []byte{0x20, 0x09}); status != 204 || len(nonUe) != 1 || !bytes.Equal(nonUe[0].PDU, []byte{0x20, 0x09}) {
		t.Fatalf("non UE: %d %+v", status, nonUe)
	}
	if status := notify(`,"lcsCorrelationId":"nope"`, []byte{0}); status != 404 {
		t.Fatalf("unknown session: %d", status)
	}
	if status, _ := post(t, srv.URL+nrf.N2NotifyPath, sbi.ContentJSON, []byte(`{"n2NotifySubscriptionId":"s"}`)); status != 400 {
		t.Fatalf("no container: %d", status)
	}
}
