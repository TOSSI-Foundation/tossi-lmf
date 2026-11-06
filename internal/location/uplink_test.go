// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package location

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Shiva-Marshall/Tossi-libs/openapi/models"
	"github.com/Shiva-Marshall/tossi-lmf/internal/amf"
	"github.com/Shiva-Marshall/tossi-lmf/internal/config"
	"github.com/Shiva-Marshall/tossi-lmf/internal/nrf"
	"github.com/Shiva-Marshall/tossi-lmf/internal/nrppa"
	"github.com/Shiva-Marshall/tossi-lmf/internal/sbi"
	"github.com/Shiva-Marshall/tossi-lmf/internal/uplink"
)

// Three cells on two gNBs. TRP 2 of gNB 2 gives its own position, TRP 3 of
// gNB 2 has none and no configured cell.
const uplinkConfigYAML = `
nfInstanceId: 6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42
nrfUri: http://nrf:8081
sbi: {registerAddress: 127.0.0.1}
plmnList: [{mcc: "001", mnc: "01"}]
positioning:
  maxResponseSeconds: 5
  ecid: {enabled: false}
  uplink: {enabled: true, granularity: 0, timingSigma: 1, activation: %ACTIVATION%}
cells:
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "000066c00", latitude: 52.52, longitude: 13.405, radius: 800, pci: 1, arfcn: 368500}
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "000066c01", latitude: 52.5272, longitude: 13.405, radius: 800, pci: 2, arfcn: 368500}
`

const (
	lat0, lon0      = 52.52, 13.405
	metresPerDegLat = 6371000.0 * math.Pi / 180
)

func offset(east, north float64) (float64, float64) {
	return lat0 + north/metresPerDegLat, lon0 + east/(metresPerDegLat*math.Cos(lat0*math.Pi/180))
}

func metres(lat1, lon1, lat2, lon2 float64) float64 {
	return math.Hypot((lon1-lon2)*metresPerDegLat*math.Cos(lat0*math.Pi/180), (lat1-lat2)*metresPerDegLat)
}

type fakeTRP struct {
	trp      nrppa.TRP
	lat, lon float64
}

type fakeGnb struct {
	id   string // gNBValue
	trps []fakeTRP
}

// uplinkAmf stands in for the AMF and two gNBs: it answers the UE
// associated procedures of the serving gNB and the non UE associated ones
// of every gNB, with UL-RTOA computed from the UE position.
type uplinkAmf struct {
	t              *testing.T
	lmfURL         string
	gnbs           []fakeGnb
	ueLat, ueLon   float64
	failMeasure    bool
	mu             sync.Mutex
	ueProcedures   []int
	nonUe          []int
	subscribed     bool
	measuredNodes  []string
	measurementSRS [][]byte
}

var srsConfig = []byte{0x00, 0xa0, 0x05, 0x9b, 0xcc}

func (f *uplinkAmf) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", sbi.ContentJSON)
	switch {
	case r.URL.Path == "/namf-comm/v1/non-ue-n2-messages/subscriptions":
		f.mu.Lock()
		f.subscribed = true
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		f.write(w, `{"n2NotifySubscriptionId":"1"}`)
		return
	case r.URL.Path == "/namf-comm/v1/non-ue-n2-messages/transfer":
		f.nonUeTransfer(w, r)
		return
	case strings.HasSuffix(r.URL.Path, "/n1-n2-messages"):
		f.ueTransfer(w, r)
		return
	}
	f.t.Errorf("AMF: unexpected %s %s", r.Method, r.URL.Path)
	w.WriteHeader(http.StatusNotFound)
}

func (f *uplinkAmf) read(r *http.Request, data any, container func() *models.N2InfoContainer) *nrppa.PDU {
	msg, problem := sbi.ReadMessage(r)
	if problem != nil {
		f.t.Errorf("AMF: %v", problem)
		return nil
	}
	if err := json.Unmarshal(msg.JSON, data); err != nil {
		f.t.Error(err)
		return nil
	}
	raw, _ := msg.Binary(container().NrppaInfo.NrppaPdu.NgapData.ContentId)
	pdu, err := nrppa.Decode(raw)
	if err != nil {
		f.t.Errorf("AMF got undecodable NRPPa: %v", err)
		return nil
	}
	return pdu
}

func (f *uplinkAmf) ueTransfer(w http.ResponseWriter, r *http.Request) {
	var data models.N1N2MessageTransferReqData
	pdu := f.read(r, &data, func() *models.N2InfoContainer { return data.N2InfoContainer })
	f.write(w, `{"cause":"N1_N2_TRANSFER_INITIATED"}`)
	if pdu == nil {
		return
	}
	f.mu.Lock()
	f.ueProcedures = append(f.ueProcedures, pdu.ProcedureCode)
	f.mu.Unlock()
	var answer interface{ Encode() ([]byte, error) }
	switch pdu.ProcedureCode {
	case nrppa.ProcPositioningInformationExch:
		answer = &nrppa.PositioningInformationResponse{TransactionID: pdu.TransactionID, SRSConfiguration: srsConfig}
	case nrppa.ProcPositioningActivation:
		answer = &nrppa.PositioningActivationResponse{TransactionID: pdu.TransactionID}
	default:
		return
	}
	b, err := answer.Encode()
	if err != nil {
		f.t.Error(err)
		return
	}
	go f.notify(`"lcsCorrelationId":"`+data.GetLcsCorrelationId()+`",`, b)
}

func (f *uplinkAmf) nonUeTransfer(w http.ResponseWriter, r *http.Request) {
	var data models.N2InformationTransferReqData
	pdu := f.read(r, &data, func() *models.N2InfoContainer { return &data.N2Information })
	f.write(w, `{"result":"N2_INFO_TRANSFER_INITIATED"}`)
	if pdu == nil {
		return
	}
	f.mu.Lock()
	f.nonUe = append(f.nonUe, pdu.ProcedureCode)
	f.mu.Unlock()
	m, err := nrppa.Parse(pdu)
	if err != nil {
		f.t.Errorf("AMF: %v", err)
		return
	}
	switch req := m.(type) {
	case *nrppa.TRPInformationRequest:
		for _, g := range f.gnbs {
			var trps []nrppa.TRP
			for _, t := range g.trps {
				trps = append(trps, t.trp)
			}
			b, err := (&nrppa.TRPInformationResponse{TransactionID: req.TransactionID, TRPs: trps}).Encode()
			if err != nil {
				f.t.Error(err)
				return
			}
			go f.notify(ranNode(g.id), b)
		}
	case *nrppa.MeasurementRequest:
		if len(data.GlobalRanNodeList) != 1 || data.GlobalRanNodeList[0].GNbId == nil {
			f.t.Errorf("measurement request not addressed to one gNB: %+v", data.GlobalRanNodeList)
			return
		}
		node := data.GlobalRanNodeList[0].GNbId.GNBValue
		f.mu.Lock()
		f.measuredNodes = append(f.measuredNodes, node)
		f.measurementSRS = append(f.measurementSRS, req.SRSConfiguration)
		f.mu.Unlock()
		var answer interface{ Encode() ([]byte, error) }
		if f.failMeasure {
			answer = &nrppa.MeasurementFailure{
				TransactionID: req.TransactionID, LMFMeasurementID: req.LMFMeasurementID,
				Cause: nrppa.Cause{Group: nrppa.CauseRadioNetwork, Value: nrppa.CauseRadioRequestedItemNotSupported},
			}
		} else {
			answer = f.measure(node, req)
		}
		b, err := answer.Encode()
		if err != nil {
			f.t.Error(err)
			return
		}
		go f.notify(ranNode(node), b)
	}
}

// measure reports UL-RTOA at k = 0: a common UE time offset plus the
// distance to each TRP.
func (f *uplinkAmf) measure(node string, req *nrppa.MeasurementRequest) *nrppa.MeasurementResponse {
	resp := &nrppa.MeasurementResponse{TransactionID: req.TransactionID, LMFMeasurementID: req.LMFMeasurementID, RANMeasurementID: 9}
	for _, g := range f.gnbs {
		if g.id != node {
			continue
		}
		for _, id := range req.TRPs {
			for _, t := range g.trps {
				if t.trp.ID != id {
					continue
				}
				tc := (2e-6 + metres(t.lat, t.lon, f.ueLat, f.ueLon)/299792458.0) / uplink.Tc
				value := (int(math.Round(tc))+985024-1)>>0 + 1
				resp.TRPs = append(resp.TRPs, nrppa.TRPMeasurement{TRPID: id, Results: []nrppa.TRPResult{
					{Type: nrppa.MeasULRTOA, RTOA: &nrppa.TimingReport{K: 0, Value: value}, SFN: 1, Slot: 2, SCS: 15},
				}})
			}
		}
	}
	return resp
}

func ranNode(gnbValue string) string {
	return `"ranNodeId":{"plmnId":{"mcc":"001","mnc":"01"},"gNbId":{"bitLength":22,"gNBValue":"` + gnbValue + `"}},`
}

func (f *uplinkAmf) notify(fields string, pdu []byte) {
	root := `{"n2NotifySubscriptionId":"1",` + fields +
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

func (f *uplinkAmf) write(w http.ResponseWriter, body string) {
	if _, err := w.Write([]byte(body)); err != nil {
		f.t.Error(err)
	}
}

func (f *uplinkAmf) procedures() (ue, nonUe []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.ueProcedures...), append([]int(nil), f.nonUe...)
}

// twoGnbs places three TRPs with a known position, as in uplinkConfigYAML.
func twoGnbs(t *testing.T) []fakeGnb {
	cell0 := nrppa.CGI{PLMN: plmn(t), CellID: 0x000066C00}
	lat1, lon1 := 52.5272, 13.405 // the second configured cell
	lat2, lon2 := offset(700, 300)
	pci2 := 2
	return []fakeGnb{
		{id: "00019b", trps: []fakeTRP{{trp: nrppa.TRP{ID: 1, CGI: &cell0}, lat: lat0, lon: lon0}}},
		{id: "00019c", trps: []fakeTRP{
			// Found by PCI only: the ARFCN is the UL point A, not the SSB one.
			{trp: nrppa.TRP{ID: 1, PCI: &pci2, ARFCN: ptr(367564), CGI: &nrppa.CGI{PLMN: plmn(t), CellID: 0x000099999}}, lat: lat1, lon: lon1},
			{trp: nrppa.TRP{ID: 2, Position: &nrppa.TRPPosition{Latitude: lat2, Longitude: lon2, Uncertainty: 1}}, lat: lat2, lon: lon2},
			{trp: nrppa.TRP{ID: 3, PCI: ptr(7)}}, // no configured cell
		}},
	}
}

func ptr[T any](v T) *T { return &v }

func newUplinkService(t *testing.T, activation string, gnbs []fakeGnb, ueEast, ueNorth float64) (*Service, *httptest.Server, *uplinkAmf) {
	t.Helper()
	c, err := config.Parse([]byte(strings.Replace(uplinkConfigYAML, "%ACTIVATION%", activation, 1)))
	if err != nil {
		t.Fatal(err)
	}
	f := &uplinkAmf{t: t, gnbs: gnbs}
	f.ueLat, f.ueLon = offset(ueEast, ueNorth)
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

func TestULTDOAOverTwoGnbs(t *testing.T) {
	s, srv, f := newUplinkService(t, "none", twoGnbs(t), 260, 330)
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 20, nil))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	if got := methods(body); len(got) != 1 || got[0] != "UL_TDOA/SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION" {
		t.Fatalf("methods %v", got)
	}
	lat := get(body, "locationEstimate", "point", "lat").(float64)
	lon := get(body, "locationEstimate", "point", "lon").(float64)
	if d := metres(lat, lon, f.ueLat, f.ueLon); d > 2 {
		t.Errorf("estimate %.2f m from the UE", d)
	}
	if body["accuracyFulfilmentIndicator"] != accuracyFulfilled {
		t.Errorf("body %v", body)
	}
	ue, nonUe := f.procedures()
	if len(ue) != 1 || ue[0] != nrppa.ProcPositioningInformationExch {
		t.Errorf("UE associated procedures %v", ue)
	}
	if len(nonUe) != 3 || nonUe[0] != nrppa.ProcTRPInformationExchange || nonUe[1] != nrppa.ProcMeasurement || nonUe[2] != nrppa.ProcMeasurement {
		t.Errorf("non UE associated procedures %v", nonUe)
	}
	f.mu.Lock()
	if !f.subscribed || len(f.measuredNodes) != 2 || !bytes.Equal(f.measurementSRS[0], srsConfig) {
		t.Errorf("subscribed %v measured %v SRS %x", f.subscribed, f.measuredNodes, f.measurementSRS)
	}
	f.mu.Unlock()

	// The TRP information is reused for the next request.
	if status, _ := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 20, nil)); status != http.StatusOK {
		t.Fatal(status)
	}
	if _, nonUe := f.procedures(); len(nonUe) != 5 || nonUe[3] != nrppa.ProcMeasurement {
		t.Errorf("non UE associated procedures %v", nonUe)
	}
	if s.Sessions().Len() != 0 {
		t.Error("session left open")
	}
}

func TestULTDOAActivatesSemiPersistentSRS(t *testing.T) {
	_, srv, f := newUplinkService(t, "semipersistent", twoGnbs(t), 100, 500)
	if status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 20, nil)); status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	waitFor(t, func() bool {
		ue, _ := f.procedures()
		return len(ue) == 3
	})
	ue, _ := f.procedures()
	if ue[0] != nrppa.ProcPositioningInformationExch || ue[1] != nrppa.ProcPositioningActivation || ue[2] != nrppa.ProcPositioningDeactivation {
		t.Errorf("UE associated procedures %v", ue)
	}
}

func TestULTDOAFailureFallsBackToCellID(t *testing.T) {
	_, srv, f := newUplinkService(t, "none", twoGnbs(t), 100, 100)
	f.failMeasure = true
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 20, nil))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	if got := methods(body); len(got) != 2 || got[0] != "UL_TDOA/UNSUCCESS" || got[1] != cellIDUsed {
		t.Errorf("methods %v", got)
	}
}

func TestULTDOASkippedWithTooFewTRPs(t *testing.T) {
	gnbs := twoGnbs(t)[:1]
	_, srv, f := newUplinkService(t, "none", gnbs, 100, 100)
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 20, nil))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	if got := methods(body); len(got) != 1 || got[0] != cellIDUsed {
		t.Errorf("methods %v", got)
	}
	if ue, nonUe := f.procedures(); len(ue) != 0 || len(nonUe) != 1 {
		t.Errorf("procedures UE %v non UE %v", ue, nonUe)
	}
}

func TestNonUeNrppaWithoutWaiterIsAccepted(t *testing.T) {
	_, _, f := newUplinkService(t, "none", nil, 0, 0)
	b, err := (&nrppa.TRPInformationFailure{TransactionID: 999}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	f.notify(ranNode("00019b"), b)
}

func TestNoTRPAnswerIsRemembered(t *testing.T) {
	_, srv, f := newUplinkService(t, "none", nil, 0, 0)
	for range 2 {
		status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 20, nil))
		if status != http.StatusOK {
			t.Fatalf("%d %v", status, body)
		}
	}
	if _, nonUe := f.procedures(); len(nonUe) != 1 || nonUe[0] != nrppa.ProcTRPInformationExchange {
		t.Errorf("non UE associated procedures %v", nonUe)
	}
}
