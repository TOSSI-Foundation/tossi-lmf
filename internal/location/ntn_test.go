// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package location

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/amf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/lpp"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrppa"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/ntn"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/uplink"
)

const ntnCellID = "0000066C0"

// The testbed: the OCUDU NTN gNB's 600 km polar orbit rising over the North
// Pole at the epoch, a UE at the pole.
var (
	ntnEpoch = time.Date(2026, 11, 11, 17, 23, 42, 0, time.UTC)
	ntnOrbit = ntn.Orbit{Epoch: ntnEpoch, Position: ntn.Vec3{0, -2826323.2, 6356752.3}, Velocity: ntn.Vec3{0, 6916.62, 3075.25}}
)

const ntnConfigYAML = `
nfInstanceId: 6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42
nrfUri: http://nrf:8081
sbi: {registerAddress: 127.0.0.1}
plmnList: [{mcc: "001", mnc: "01"}]
positioning:
  maxResponseSeconds: 10
  ecid: {enabled: false}
  ntn:
    enabled: true
    minRounds: 10
    minSpanSeconds: %SPAN%
    roundIntervalMs: 1
    rangeSigma: 20
    satellites:
      - id: 0
        epoch: 2026-11-11T17:23:42Z
        position: [0, -2826323.2, 6356752.3]
        velocity: [0, 6916.62, 3075.25]
        rangeInstant: "%INSTANT%"
        cells: ["0000066c0"]
cells:
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "0000066c0", latitude: 90, longitude: 0, radius: 50000, pci: 1, arfcn: 398064}
`

// ntnWorld stands in for the AMF, the satellite gNB and the UE: the gNB
// answers NRPPa with its Rx-Tx time difference, the UE answers LPP with its
// own, both from the orbit and a UE at the pole, on a clock that moves on
// by step for every location information request. The link is physical:
// the downlink leg is the range when the satellite sends DL subframe i, the
// uplink leg the range when UL subframe j reaches it; with emulator set it
// is the whole round trip at j, as the OCUDU rfsim channel applies it.
type ntnWorld struct {
	t        *testing.T
	lmfURL   string
	mu       sync.Mutex
	clock    time.Time
	step     time.Duration
	sfn0     float64 // Unix seconds
	noiseM   float64
	emulator bool
	rng      *rand.Rand
	ueSeq    map[string]int // per LPP session, from 0, as the OAI UE numbers them
	lpp      []string       // LPP bodies the UE got
	nonUe    []int
	lastSFN  int
	slot     int
}

const gnbRxTx = -13.345e-6 // the gNB half, nearly constant with UE pre-compensation

func (f *ntnWorld) write(w http.ResponseWriter, body string) {
	if _, err := w.Write([]byte(body)); err != nil {
		f.t.Error(err)
	}
}

func (f *ntnWorld) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func (f *ntnWorld) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", sbi.ContentJSON)
	switch {
	case r.URL.Path == "/namf-comm/v1/non-ue-n2-messages/subscriptions":
		w.WriteHeader(http.StatusCreated)
		f.write(w, `{"n2NotifySubscriptionId":"1"}`)
	case r.URL.Path == "/namf-comm/v1/non-ue-n2-messages/transfer":
		f.nonUeTransfer(w, r)
	case strings.HasSuffix(r.URL.Path, "/n1-n2-messages"):
		f.ueTransfer(w, r)
	default:
		f.t.Errorf("AMF: unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

// frame is the radio frame and slot (15 kHz) of the clock.
func (f *ntnWorld) frame() (sfn, slot int, at time.Time) {
	t := float64(f.clock.UnixNano())/1e9 - f.sfn0
	frames := math.Floor(t / 0.01)
	slot = int((t - frames*0.01) / 1e-3)
	sfn = int(frames) % 1024
	sec := f.sfn0 + frames*0.01 + float64(slot)*1e-3
	return sfn, slot, time.Unix(0, int64(sec*1e9)).UTC()
}

// rangeAt is the distance from the satellite at t to the UE.
func (f *ntnWorld) rangeAt(t time.Time) float64 {
	sat, err := ntnOrbit.At(t)
	if err != nil {
		f.t.Fatal(err)
	}
	return sat.Sub(ntn.Geodetic(90, 0, 0)).Norm()
}

// roundTrip is the UE's whole Rx-Tx (offset included) for DL subframe i
// sent at dl, and the subframe offset to the UL subframe j it pairs with.
func (f *ntnWorld) roundTrip(dl time.Time) (ueTotal float64, offset int) {
	offset = int(math.Round((2*f.rangeAt(dl)/ntn.SpeedOfLight - gnbRxTx) / 1e-3))
	// UL subframe j reaches the gNB gnbRxTx after its own subframe j starts.
	up := dl.Add(time.Duration(offset)*time.Millisecond + time.Duration(gnbRxTx*1e9))
	down := f.rangeAt(dl)
	if f.emulator {
		down = f.rangeAt(up)
	}
	legs := down + f.rangeAt(up) + 2*f.noiseM*f.rng.NormFloat64()
	return legs/ntn.SpeedOfLight - gnbRxTx, offset
}

func (f *ntnWorld) ueTransfer(w http.ResponseWriter, r *http.Request) {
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
	f.write(w, `{"cause":"N1_N2_TRANSFER_INITIATED"}`)
	correlation := data.GetLcsCorrelationId()
	if c := data.N1MessageContainer; c != nil {
		raw, _ := msg.Binary(c.N1MessageContent.ContentId)
		f.uePDU(correlation, raw)
		return
	}
	raw, _ := msg.Binary(data.N2InfoContainer.NrppaInfo.NrppaPdu.NgapData.ContentId)
	pdu, err := nrppa.Decode(raw)
	if err != nil {
		f.t.Error(err)
		return
	}
	if pdu.ProcedureCode == nrppa.ProcPositioningInformationExch {
		b, err := (&nrppa.PositioningInformationResponse{TransactionID: pdu.TransactionID, SRSConfiguration: srsConfig}).Encode()
		if err != nil {
			f.t.Error(err)
			return
		}
		go f.notifyN2(`"lcsCorrelationId":"`+correlation+`",`, b)
	}
}

// uePDU answers a downlink LPP message as the UE. The LMF's downlink
// bodies come back from lpp.Decode as Unrecognised, with their index.
func (f *ntnWorld) uePDU(correlation string, raw []byte) {
	m, err := lpp.Decode(raw)
	if err != nil || m.Transaction == nil {
		f.t.Errorf("UE: LPP %x: %v", raw, err)
		return
	}
	index := -1
	if u, ok := m.Body.(*lpp.Unrecognised); ok {
		index = u.Index
	}
	names := map[int]string{0: "requestCapabilities", 3: "provideAssistanceData", 4: "requestLocationInformation"}
	f.mu.Lock()
	f.lpp = append(f.lpp, names[index])
	f.mu.Unlock()
	var answer []byte
	switch index {
	case 0: // the OAI UE's capabilities (sequence number 0), in this transaction
		f.mu.Lock()
		f.ueSeq[correlation]++
		f.mu.Unlock()
		answer = withTransaction(f.t, capabilitiesVector(f.t), m.Transaction.Number)
	case 4:
		answer = f.locationInformation(correlation, m.Transaction.Number)
	default:
		return
	}
	go f.notifyN1(correlation, answer)
}

// withTransaction sets the transaction number of an LPP PDU whose header
// has a transaction ID: bits 7 to 14, after four presence bits, the
// extension bit and the initiator.
func withTransaction(t *testing.T, pdu []byte, number int) []byte {
	t.Helper()
	out := append([]byte(nil), pdu...)
	out[0] = out[0]&^0x01 | byte(number>>7)
	out[1] = out[1]&0x01 | byte(number<<1)
	m, err := lpp.Decode(out)
	if err != nil || m.Transaction.Number != number {
		t.Fatalf("transaction %d not set: %v", number, err)
	}
	return out
}

func capabilitiesVector(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../lpp/testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]string
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(v["provide_capabilities_multi_rtt"])
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// locationInformation measures the UE half at the clock and moves the clock
// on.
func (f *ntnWorld) locationInformation(correlation string, number int) []byte {
	f.mu.Lock()
	f.clock = f.clock.Add(f.step)
	sfn, slot, at := f.frame()
	f.lastSFN, f.slot = sfn, slot
	total, offset := f.roundTrip(at)
	seq := f.ueSeq[correlation] % 256
	f.ueSeq[correlation]++
	f.mu.Unlock()
	pci := 1
	m := &lpp.Message{
		Transaction: &lpp.TransactionID{Initiator: lpp.InitiatorLocationServer, Number: number}, EndTransaction: true, SequenceNumber: &seq,
		Body: &lpp.ProvideLocationInformation{MultiRTT: &lpp.MultiRTTMeasurements{Elements: []lpp.MultiRTTElement{{
			DLPRSID: 0, PCI: &pci, RxTx: lpp.ReportFor(total-float64(offset)*1e-3, 0),
			TimeStamp: lpp.TimeStamp{SFN: sfn, SCS: 15, Slot: slot},
			Quality:   lpp.TimingQuality{Value: 20, Resolution: 1},
			NTN:       &lpp.NTNRxTx{SubframeOffset: offset},
		}}}},
	}
	b, err := lpp.Encode(m)
	if err != nil {
		f.t.Error(err)
	}
	return b
}

func (f *ntnWorld) nonUeTransfer(w http.ResponseWriter, r *http.Request) {
	msg, problem := sbi.ReadMessage(r)
	if problem != nil {
		f.t.Errorf("AMF: %v", problem)
		return
	}
	var data models.N2InformationTransferReqData
	if err := json.Unmarshal(msg.JSON, &data); err != nil {
		f.t.Error(err)
		return
	}
	f.write(w, `{"result":"N2_INFO_TRANSFER_INITIATED"}`)
	raw, _ := msg.Binary(data.N2Information.NrppaInfo.NrppaPdu.NgapData.ContentId)
	pdu, err := nrppa.Decode(raw)
	if err != nil {
		f.t.Error(err)
		return
	}
	f.mu.Lock()
	f.nonUe = append(f.nonUe, pdu.ProcedureCode)
	f.mu.Unlock()
	m, err := nrppa.Parse(pdu)
	if err != nil {
		f.t.Error(err)
		return
	}
	var answer interface{ Encode() ([]byte, error) }
	switch req := m.(type) {
	case *nrppa.TRPInformationRequest:
		sfn0 := uint64((f.sfn0 + epoch1900) * (1 << 32))
		pci, arfcn := 1, 398064
		answer = &nrppa.TRPInformationResponse{TransactionID: req.TransactionID, TRPs: []nrppa.TRP{{
			ID: 1, PCI: &pci, ARFCN: &arfcn, CGI: &nrppa.CGI{PLMN: plmn(f.t), CellID: 0x0000066C0},
			Position: &nrppa.TRPPosition{Latitude: 90, Longitude: 0}, SFNInitialisationTime: &sfn0,
			PRS: []nrppa.PRSResourceSet{{
				Bandwidth: 7, PointA: 397344, CombSize: 1, Periodicity: 10, SlotOffset: 5, Symbols: 1,
				Resources: []nrppa.PRSResource{{SequenceID: 1, SymbolOffset: 4}},
			}},
		}}}
	case *nrppa.MeasurementRequest:
		f.mu.Lock()
		sfn, slot := f.lastSFN, f.slot
		f.mu.Unlock()
		// TS 38.133 table 13.2.1-1: below zero, value v holds
		// [v - 985025, v - 985024) Tc.
		value := int(math.Floor(gnbRxTx/uplink.Tc)) + 985025
		answer = &nrppa.MeasurementResponse{
			TransactionID: req.TransactionID, LMFMeasurementID: req.LMFMeasurementID, RANMeasurementID: 3,
			TRPs: []nrppa.TRPMeasurement{{TRPID: 1, Results: []nrppa.TRPResult{
				{Type: nrppa.MeasGNBRxTxTimeDiff, RTOA: &nrppa.TimingReport{K: 0, Value: value}, SFN: sfn, Slot: slot, SCS: 15},
			}}},
		}
	default:
		return
	}
	b, err := answer.Encode()
	if err != nil {
		f.t.Error(err)
		return
	}
	go f.notifyN2(ranNode("00019b"), b)
}

func (f *ntnWorld) notifyN2(fields string, pdu []byte) {
	root := `{"n2NotifySubscriptionId":"1",` + fields +
		`"n2InfoContainer":{"n2InformationClass":"NRPPa","nrppaInfo":{"nrppaPdu":{"ngapIeType":"NRPPA_PDU","ngapData":{"contentId":"n2"}}}}}`
	f.post(nrf.N2NotifyPath, root, sbi.Part{ContentID: "n2", ContentType: sbi.ContentNGAP, Data: pdu})
}

func (f *ntnWorld) notifyN1(correlation string, pdu []byte) {
	root := `{"n1MessageContainer":{"n1MessageClass":"LPP","n1MessageContent":{"contentId":"lpp"}},"lcsCorrelationId":"` + correlation + `"}`
	f.post(nrf.N1NotifyPath, root, sbi.Part{ContentID: "lpp", ContentType: sbi.ContentNAS, Data: pdu})
}

func (f *ntnWorld) post(path, root string, part sbi.Part) {
	body, contentType, err := sbi.EncodeMultipart([]byte(root), part)
	if err != nil {
		f.t.Error(err)
		return
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, f.lmfURL+path, bytes.NewReader(body))
	if err != nil {
		f.t.Error(err)
		return
	}
	req.Header.Set("Content-Type", contentType)
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		return // the session may be over
	}
	_ = rsp.Body.Close()
}

// ntnSetup is how a test world differs from the default: a physical link,
// 15 m of range noise, the default range instant.
type ntnSetup struct {
	instant  string
	emulator bool
	noiseM   float64
}

// newNTNService starts the world 10 s after the epoch.
func newNTNService(t *testing.T, minSpan string, step time.Duration) (*Service, *httptest.Server, *ntnWorld) {
	t.Helper()
	return newNTNWorld(t, minSpan, step, ntnSetup{noiseM: 15})
}

func newNTNWorld(t *testing.T, minSpan string, step time.Duration, setup ntnSetup) (*Service, *httptest.Server, *ntnWorld) {
	t.Helper()
	yml := strings.Replace(ntnConfigYAML, "%SPAN%", minSpan, 1)
	yml = strings.Replace(yml, "%INSTANT%", setup.instant, 1)
	c, err := config.Parse([]byte(yml))
	if err != nil {
		t.Fatal(err)
	}
	f := &ntnWorld{
		t: t, clock: ntnEpoch.Add(10 * time.Second), step: step, rng: rand.New(rand.NewPCG(7, 8)), noiseM: setup.noiseM, emulator: setup.emulator, ueSeq: map[string]int{},
		sfn0: float64(ntnEpoch.Add(-1234*time.Millisecond).UnixNano()) / 1e9,
	}
	amfServer := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(amfServer.Close)
	client := amf.NewClient(amfServer.Client(), resolver{root: amfServer.URL}, c.NfInstanceID)
	s := NewService(c, client, slog.New(slog.NewTextHandler(testLog(t), &slog.HandlerOptions{Level: slog.LevelDebug})))
	s.now = f.now
	mux := http.NewServeMux()
	s.Routes(mux)
	lmf := httptest.NewServer(mux)
	t.Cleanup(lmf.Close)
	f.lmfURL = lmf.URL
	return s, lmf, f
}

func ntnInput(t *testing.T, hAccuracy float32, correlation string) []byte {
	return ecidInput(t, hAccuracy, func(in *models.InputData) {
		in.SetCorrelationID(correlation)
		in.SetNcgi(models.Ncgi{PlmnId: models.PlmnId{Mcc: "001", Mnc: "01"}, NrCellId: ntnCellID})
	})
}

// Rounds every 8 s over the satellite's whole pass: the UE half over LPP and
// the gNB half over NRPPa give a fix at the pole.
func TestNTNMultiRTTOverAPass(t *testing.T) {
	s, srv, f := newNTNService(t, "600", 8*time.Second)
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ntnInput(t, 1000, "corr-ntn"))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	if got := methods(body); len(got) != 1 || got[0] != "MULTI-RTT/SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION" {
		t.Fatalf("methods %v", got)
	}
	lat := get(body, "locationEstimate", "point", "lat").(float64)
	lon := get(body, "locationEstimate", "point", "lon").(float64)
	// 15 m of noise on about 75 rounds over the pass.
	if d := ntn.Geodetic(lat, lon, 0).Sub(ntn.Geodetic(90, 0, 0)).Norm(); d > 60 {
		t.Errorf("estimate %.0f m from the UE", d)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.lpp) < 3 || f.lpp[0] != "requestCapabilities" || f.lpp[1] != "provideAssistanceData" || f.lpp[2] != "requestLocationInformation" {
		t.Errorf("LPP to the UE %v", f.lpp[:min(len(f.lpp), 4)])
	}
	if len(f.nonUe) < 2 || f.nonUe[0] != nrppa.ProcTRPInformationExchange || f.nonUe[1] != nrppa.ProcMeasurement {
		t.Errorf("non UE associated procedures %v", f.nonUe[:min(len(f.nonUe), 3)])
	}
	if s.Sessions().Len() != 0 {
		t.Error("session left open")
	}
}

// Exact round trips give the UE to the reporting step, when the range is
// placed where the link puts it: the midpoint of the two legs for a real
// link, UL subframe j for the rfsim emulator. Placed at j, a real link's
// ranges are off by up to the range rate times half the round trip, and
// the fix moves by tens of metres.
func TestNTNRangeInstant(t *testing.T) {
	for _, c := range []struct {
		name     string
		setup    ntnSetup
		min, max float64
	}{
		{"physical link, midpoint", ntnSetup{}, 0, 0.5},
		{"emulator, uplink", ntnSetup{instant: "uplink", emulator: true}, 0, 0.5},
		{"physical link placed at uplink", ntnSetup{instant: "uplink"}, 10, 1e4},
		{"emulator placed at midpoint", ntnSetup{instant: "midpoint", emulator: true}, 10, 1e4},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, srv, _ := newNTNWorld(t, "600", 8*time.Second, c.setup)
			status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ntnInput(t, 1000, "corr-exact"))
			if status != http.StatusOK {
				t.Fatalf("%d %v", status, body)
			}
			if got := methods(body); len(got) != 1 || !strings.HasPrefix(got[0], "MULTI-RTT/SUCCESS") {
				t.Fatalf("methods %v", got)
			}
			lat := get(body, "locationEstimate", "point", "lat").(float64)
			lon := get(body, "locationEstimate", "point", "lon").(float64)
			d := ntn.Geodetic(lat, lon, 0).Sub(ntn.Geodetic(90, 0, 0)).Norm()
			t.Logf("%.2f m from the UE", d)
			if d < c.min || d > c.max {
				t.Errorf("estimate %.2f m from the UE, want %g to %g", d, c.min, c.max)
			}
		})
	}
}

func TestRoundInstant(t *testing.T) {
	dl := time.Date(2026, 11, 11, 18, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		sat  config.Satellite
		want time.Duration
	}{
		{config.Satellite{}, 9 * time.Millisecond},
		{config.Satellite{RangeInstant: config.RangeAtMidpoint}, 9 * time.Millisecond},
		{config.Satellite{RangeInstant: config.RangeAtUplink}, 18 * time.Millisecond},
		{config.Satellite{RangeInstant: config.RangeAtUplink, TimeOffsetUs: 1600}, 19600 * time.Microsecond},
		{config.Satellite{TimeOffsetUs: -250.5}, 8749500 * time.Nanosecond},
	} {
		if got := roundInstant(dl, 18, &c.sat).Sub(dl); got != c.want {
			t.Errorf("%+v: %v, want %v", c.sat, got, c.want)
		}
	}
}

// A request that cannot cover enough of the pass falls back to Cell ID; its
// rounds are kept, and the capabilities are not asked again.
func TestNTNMultiRTTTooShortFallsBack(t *testing.T) {
	s, srv, f := newNTNService(t, "600", 50*time.Millisecond)
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 1000, func(in *models.InputData) {
		in.SetCorrelationID("corr-short")
		in.SetNcgi(models.Ncgi{PlmnId: models.PlmnId{Mcc: "001", Mnc: "01"}, NrCellId: ntnCellID})
		in.SetMaxRespTime(2)
	}))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, body)
	}
	if got := methods(body); len(got) != 2 || got[0] != "MULTI-RTT/UNSUCCESS" || !strings.HasPrefix(got[1], "CELLID/") {
		t.Fatalf("methods %v", got)
	}
	s.ntn.mu.Lock()
	h := s.ntn.history["imsi-001010000000001"]
	s.ntn.mu.Unlock()
	if h == nil || len(h.rounds) < 5 {
		t.Fatalf("history %+v", h)
	}
	f.mu.Lock()
	asked := strings.Count(strings.Join(f.lpp, ","), "requestCapabilities")
	f.mu.Unlock()
	if asked != 1 {
		t.Errorf("capabilities asked %d times", asked)
	}
}

// The UE numbers every LPP session from 0: the first answer of the next
// request is not a repeat of the last one of this request.
func TestNTNEachRequestIsItsOwnLPPSession(t *testing.T) {
	s, srv, _ := newNTNService(t, "600", 50*time.Millisecond)
	rounds := func() int {
		s.ntn.mu.Lock()
		defer s.ntn.mu.Unlock()
		if h := s.ntn.history["imsi-001010000000001"]; h != nil {
			return len(h.rounds)
		}
		return 0
	}
	var after []int
	for _, c := range []string{"corr-a", "corr-b", "corr-c"} {
		status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 1000, func(in *models.InputData) {
			in.SetCorrelationID(c)
			in.SetNcgi(models.Ncgi{PlmnId: models.PlmnId{Mcc: "001", Mnc: "01"}, NrCellId: ntnCellID})
			in.SetMaxRespTime(1)
		}))
		if status != http.StatusOK {
			t.Fatalf("%d %v", status, body)
		}
		after = append(after, rounds())
	}
	if after[0] == 0 || after[1] <= after[0] || after[2] <= after[1] {
		t.Errorf("rounds after each request %v", after)
	}
}

// Cells not carried by a satellite do not start NTN Multi-RTT.
func TestNTNNotForTerrestrialCell(t *testing.T) {
	_, srv, f := newNTNService(t, "60", 8*time.Second)
	status, body := post(t, srv.URL+DetermineLocation, sbi.ContentJSON, ecidInput(t, 10, func(in *models.InputData) {
		in.SetNcgi(models.Ncgi{PlmnId: models.PlmnId{Mcc: "001", Mnc: "01"}, NrCellId: "000066C00"})
	}))
	if status == http.StatusOK {
		t.Fatalf("unknown terrestrial cell located: %v", body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.lpp) != 0 {
		t.Errorf("LPP sent %v", f.lpp)
	}
}

func TestFrameTimeResolvesTheSFNCycle(t *testing.T) {
	sfn0 := 1794417390.276693
	now := time.Unix(1794417394, 600_000_000)
	at := frameTime(sfn0, 432, 0, 15, now) // 4.32 s after SFN 0
	if d := math.Abs(float64(at.UnixNano())/1e9 - (sfn0 + 4.32)); d > 1e-6 {
		t.Errorf("%v off by %v s", at, d)
	}
	// Three cycles on, the same frame.
	at = frameTime(sfn0, 432, 5, 15, now.Add(3*10240*time.Millisecond))
	if d := math.Abs(float64(at.UnixNano())/1e9 - (sfn0 + 3*10.24 + 4.325)); d > 1e-6 {
		t.Errorf("%v off by %v s", at, d)
	}
	// A measurement reported 9 s late, or seen 0.8 s early on a gNB clock
	// that runs ahead, is still placed in its own cycle; at 30 kHz a slot is
	// 0.5 ms.
	measured := sfn0 + 5*10.24 + 7.005
	for _, c := range []struct {
		age float64
		scs int
	}{{0.2, 15}, {6, 15}, {9.0, 15}, {-0.8, 15}, {3, 30}} {
		slot, want := 5, measured
		if c.scs == 30 {
			slot, want = 10, measured
		}
		nowAt := time.Unix(0, int64((measured+c.age)*1e9))
		at := frameTime(sfn0, 700, slot, c.scs, nowAt)
		if d := math.Abs(float64(at.UnixNano())/1e9 - want); d > 1e-6 {
			t.Errorf("age %v s at %d kHz: off by %v s", c.age, c.scs, d)
		}
	}
}
