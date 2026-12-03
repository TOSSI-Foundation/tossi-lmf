// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
)

const testID = "6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42"

func testConfig(t *testing.T, nrfURI, registerAddress string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte("nfInstanceId: " + testID + "\nlmfId: lmf-a\nnrfUri: " + nrfURI +
		"\nheartbeatSeconds: 1\nsbi: {registerAddress: " + registerAddress + ", port: 8000}\nplmnList: [{mcc: \"001\", mnc: \"01\"}]\n"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The profile goes on the wire with the attribute names of TS 29.510 and
// carries what the AMF needs to select the LMF and to reach its callbacks.
func TestProfileWireFormat(t *testing.T) {
	raw, err := sbi.Marshal(Profile(testConfig(t, "http://nrf:8081", "10.1.2.3")))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, bad := range []string{"null", `"NfInstanceId"`, `"LmfInfo"`} {
		if strings.Contains(text, bad) {
			t.Fatalf("profile contains %s: %s", bad, text)
		}
	}
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p["nfInstanceId"] != testID || p["nfType"] != "LMF" || p["nfStatus"] != "REGISTERED" || p["heartBeatTimer"] != 1.0 {
		t.Fatalf("profile head %v", p)
	}
	if p["ipv4Addresses"].([]any)[0] != "10.1.2.3" {
		t.Fatalf("ipv4Addresses %v", p["ipv4Addresses"])
	}
	lmfInfo := p["lmfInfo"].(map[string]any)
	if lmfInfo["lmfId"] != "lmf-a" || lmfInfo["servingRatTypes"].([]any)[0] != "NR" {
		t.Fatalf("lmfInfo %v", lmfInfo)
	}
	subs := p["defaultNotificationSubscriptions"].([]any)
	n1 := subs[0].(map[string]any)
	n2 := subs[1].(map[string]any)
	if n1["notificationType"] != "N1_MESSAGES" || n1["n1MessageClass"] != "LPP" || n1["callbackUri"] != "http://10.1.2.3:8000"+N1NotifyPath ||
		n2["notificationType"] != "N2_INFORMATION" || n2["n2InformationClass"] != "NRPPa" || n2["callbackUri"] != "http://10.1.2.3:8000"+N2NotifyPath {
		t.Fatalf("subscriptions %v", subs)
	}
	service := p["nfServiceList"].(map[string]any)[ServiceInstanceID].(map[string]any)
	if service["serviceName"] != "nlmf-loc" || service["scheme"] != "http" ||
		service["versions"].([]any)[0].(map[string]any)["apiFullVersion"] != LocationAPIFull {
		t.Fatalf("service %v", service)
	}
	endpoint := service["ipEndPoints"].([]any)[0].(map[string]any)
	if endpoint["ipv4Address"] != "10.1.2.3" || endpoint["port"] != 8000.0 || endpoint["transport"] != "TCP" {
		t.Fatalf("endpoint %v", endpoint)
	}
	if len(p["nfServices"].([]any)) != 1 {
		t.Fatalf("nfServices %v", p["nfServices"])
	}
}

func TestProfileWithFqdn(t *testing.T) {
	p := Profile(testConfig(t, "http://nrf:8081", "lmf.aether-5gc.svc.cluster.local"))
	if p.GetFqdn() != "lmf.aether-5gc.svc.cluster.local" || len(p.Ipv4Addresses) != 0 {
		t.Fatalf("fqdn %q ipv4 %v", p.GetFqdn(), p.Ipv4Addresses)
	}
	discovered := models.NFProfileDiscovery{NfInstanceId: p.NfInstanceId, NfServices: p.NfServices}
	discovered.SetFqdn(p.GetFqdn())
	if got := ServiceApiRoot(discovered, models.SERVICENAME_NLMF_LOC); got != "http://lmf.aether-5gc.svc.cluster.local:8000" {
		t.Fatalf("apiRoot %q", got)
	}
}

type fakeNRF struct {
	mu        sync.Mutex
	calls     []string
	profile   map[string]any
	forget    int // answer the next heartbeat with this status
	discovery models.SearchResult
}

func (f *fakeNRF) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /nnrf-nfm/v1/nf-instances/{id}", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		f.mu.Lock()
		f.calls = append(f.calls, "register")
		if err := json.Unmarshal(raw, &f.profile); err != nil {
			t.Error(err)
		}
		f.mu.Unlock()
		if r.PathValue("id") != testID || r.Header.Get("Content-Type") != sbi.ContentJSON {
			t.Errorf("register %s %s", r.PathValue("id"), r.Header.Get("Content-Type"))
		}
		w.Header().Set("Content-Type", sbi.ContentJSON)
		w.WriteHeader(http.StatusCreated)
		if _, err := w.Write([]byte(`{"nfInstanceId":"` + testID + `","heartBeatTimer":1}`)); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc("PATCH /nnrf-nfm/v1/nf-instances/{id}", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "heartbeat")
		if r.Header.Get("Content-Type") != sbi.ContentPatchJSON || !strings.Contains(string(raw), `"path":"/nfStatus"`) {
			t.Errorf("heartbeat %s %s", r.Header.Get("Content-Type"), raw)
		}
		if f.forget != 0 {
			status := f.forget
			f.forget = 0
			sbi.WriteProblem(w, &sbi.Problem{Status: status, Cause: "RESOURCE_NOT_FOUND"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /nnrf-nfm/v1/nf-instances/{id}", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, "deregister")
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /nnrf-disc/v1/nf-instances", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.calls = append(f.calls, "discover "+q.Get("target-nf-type")+" "+q.Get("target-nf-instance-id")+" "+q.Get("requester-nf-type"))
		result := f.discovery
		f.mu.Unlock()
		raw, err := json.Marshal(result)
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", sbi.ContentJSON)
		if _, err := w.Write(raw); err != nil {
			t.Error(err)
		}
	})
	return mux
}

func (f *fakeNRF) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// The profile can vanish from the NRF (another pod with the same instance ID
// deregistered it). TS 29.510 5.2.2.3.2 answers the heartbeat with 404,
// TossiCore NRFs with 500; the LMF registers again on either.
func TestRegisterHeartbeatReRegisterDeregister(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) { testReRegister(t, status) })
	}
}

func testReRegister(t *testing.T, status int) {
	nrf := &fakeNRF{forget: status}
	srv := httptest.NewServer(nrf.handler(t))
	t.Cleanup(srv.Close)
	client := NewClient(testConfig(t, srv.URL, "10.1.2.3"), srv.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { client.Run(ctx); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		calls := nrf.seen()
		// register, heartbeat rejected, register again, heartbeat.
		if len(calls) >= 4 {
			if calls[0] != "register" || calls[1] != "heartbeat" || calls[2] != "register" || calls[3] != "heartbeat" {
				t.Fatalf("calls %v", calls)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("calls %v", calls)
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-done
	calls := nrf.seen()
	if calls[len(calls)-1] != "deregister" {
		t.Fatalf("last call %v", calls)
	}
}

func TestAmfDiscoveryIsCached(t *testing.T) {
	port := int32(29518)
	address := "10.9.9.9"
	nrf := &fakeNRF{discovery: models.SearchResult{NfInstances: []models.NFProfileDiscovery{{
		NfInstanceId: "amf-1",
		NfType:       models.NFTYPE_AMF,
		NfStatus:     models.NFSTATUS_REGISTERED,
		NfServices: []models.NFService{{
			ServiceInstanceId: "0", ServiceName: models.SERVICENAME_NAMF_COMM, Scheme: models.URISCHEME_HTTP,
			NfServiceStatus: models.NFSERVICESTATUS_REGISTERED,
			IpEndPoints:     []models.IpEndPoint{{Ipv4Address: &address, Port: &port}},
		}},
	}}}}
	srv := httptest.NewServer(nrf.handler(t))
	t.Cleanup(srv.Close)
	client := NewClient(testConfig(t, srv.URL, "10.1.2.3"), srv.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	for range 2 {
		root, err := client.AmfApiRoot(context.Background(), "amf-1")
		if err != nil || root != "http://10.9.9.9:29518" {
			t.Fatalf("root %q err %v", root, err)
		}
	}
	if calls := nrf.seen(); len(calls) != 1 || calls[0] != "discover AMF amf-1 LMF" {
		t.Fatalf("calls %v", calls)
	}
	client.ForgetAmf("amf-1")
	if _, err := client.AmfApiRoot(context.Background(), "amf-2"); err == nil {
		t.Fatal("unknown AMF found")
	}
}

const amfRoot = "https://amf:29518"

func TestServiceApiRootPrefix(t *testing.T) {
	service := func(prefix string) models.NFProfileDiscovery {
		s := models.NFService{
			ServiceInstanceId: "1",
			ServiceName:       models.SERVICENAME_NAMF_COMM,
			Scheme:            models.URISCHEME_HTTPS,
			NfServiceStatus:   models.NFSERVICESTATUS_REGISTERED,
			Fqdn:              new("amf"),
			IpEndPoints:       []models.IpEndPoint{{Port: new(int32(29518))}},
		}
		if prefix != "" {
			s.ApiPrefix = &prefix
		}
		return models.NFProfileDiscovery{NfServices: []models.NFService{s}}
	}
	for prefix, want := range map[string]string{
		"":                   amfRoot,
		"/operator/5gc":      amfRoot + "/operator/5gc", // TS 29.501 4.4.1
		amfRoot:              amfRoot,                   // TossiCore style
		amfRoot + "/":        amfRoot,
		"http://10.0.0.1:80": "http://10.0.0.1:80",
	} {
		if got := ServiceApiRoot(service(prefix), models.SERVICENAME_NAMF_COMM); got != want {
			t.Errorf("apiPrefix %q: apiRoot %q, want %q", prefix, got, want)
		}
	}
}
