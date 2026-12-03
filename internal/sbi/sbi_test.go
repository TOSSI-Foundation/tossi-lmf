// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package sbi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
)

func TestMultipartRoundTrip(t *testing.T) {
	root := []byte(`{"n1MessageContainer":{"n1MessageClass":"LPP","n1MessageContent":{"contentId":"lpp"}}}`)
	body, contentType, err := EncodeMultipart(root, Part{ContentID: "lpp", ContentType: ContentNAS, Data: []byte{1, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(contentType, "multipart/related;") || !strings.Contains(contentType, `type="application/json"`) {
		t.Fatalf("content type %q", contentType)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", bytes.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	m, problem := ReadMessage(r)
	if problem != nil {
		t.Fatal(problem)
	}
	if !bytes.Equal(m.JSON, root) {
		t.Fatalf("root %s", m.JSON)
	}
	if data, ok := m.Binary("lpp"); !ok || !bytes.Equal(data, []byte{1, 2, 3}) {
		t.Fatalf("binary %v %v", data, ok)
	}
}

// A peer may put the root anywhere when it names it with "start", and may
// write Content-IDs in angle brackets (RFC 2387, RFC 2392).
func TestMultipartStartParameterAndBracketedIDs(t *testing.T) {
	raw := "--b\r\nContent-Type: application/vnd.3gpp.ngap\r\nContent-Id: <ngap1>\r\n\r\n\x00\x05\r\n" +
		"--b\r\nContent-Type: application/json\r\nContent-Id: <root>\r\n\r\n{\"a\":1}\r\n--b--\r\n"
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(raw))
	r.Header.Set("Content-Type", `multipart/related; boundary=b; type="application/json"; start="<root>"`)
	m, problem := ReadMessage(r)
	if problem != nil {
		t.Fatal(problem)
	}
	if string(m.JSON) != `{"a":1}` {
		t.Fatalf("root %q", m.JSON)
	}
	if data, ok := m.Binary("ngap1"); !ok || !bytes.Equal(data, []byte{0, 5}) {
		t.Fatalf("binary %v", data)
	}
}

func TestReadMessageRejects(t *testing.T) {
	cases := map[string]struct {
		contentType, body string
		status            int
	}{
		"text":        {"text/plain", "x", http.StatusUnsupportedMediaType},
		"no boundary": {"multipart/related", "x", http.StatusBadRequest},
		"no root":     {"multipart/related; boundary=b", "--b\r\nContent-Type: application/vnd.3gpp.ngap\r\nContent-Id: x\r\n\r\n\x00\r\n--b--\r\n", http.StatusBadRequest},
		"anonymous":   {"multipart/related; boundary=b", "--b\r\nContent-Type: application/json\r\n\r\n{}\r\n--b\r\nContent-Type: application/vnd.3gpp.ngap\r\n\r\n\x00\r\n--b--\r\n", http.StatusBadRequest},
	}
	for name, c := range cases {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.contentType)
		if _, problem := ReadMessage(r); problem == nil || problem.Status != c.status {
			t.Errorf("%s: problem %v", name, problem)
		}
	}
}

func TestProblemBody(t *testing.T) {
	w := httptest.NewRecorder()
	WriteProblem(w, MandatoryIEMissing("ldrReference"))
	if w.Code != http.StatusBadRequest || w.Header().Get("Content-Type") != ContentProblemJSON {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != 400.0 || body["cause"] != "MANDATORY_IE_MISSING" || body["title"] != "Bad Request" {
		t.Fatalf("body %v", body)
	}
	params, _ := body["invalidParams"].([]any)
	if len(params) != 1 || params[0].(map[string]any)["param"] != "/ldrReference" {
		t.Fatalf("invalidParams %v", body["invalidParams"])
	}
}

// Marshal leaves unset nullable attributes out, where encoding/json on the
// generated struct writes them as null.
func TestMarshalUsesOpenAPIPresence(t *testing.T) {
	point := models.NewPoint(models.GeographicalCoordinates{Lat: 1, Lon: 2}, models.SUPPORTEDGADSHAPES_POINT)
	raw, err := Marshal(models.LocationDataExt{LocationEstimate: models.GeographicArea{Point: point}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "null") || strings.Contains(string(raw), "ueAreaInd") {
		t.Fatalf("encoded %s", raw)
	}
}

// A nested model without MarshalJSON (GlobalRanNodeId in older Tossi-libs)
// still gets its OpenAPI names.
func TestMarshalNestedModels(t *testing.T) {
	data := models.N2InformationTransferReqData{
		GlobalRanNodeList: []models.GlobalRanNodeId{{PlmnId: models.PlmnId{Mcc: "001", Mnc: "01"}, GNbId: &models.GNbId{BitLength: 22, GNBValue: "000001"}}},
		N2Information:     models.N2InfoContainer{N2InformationClass: models.N2INFORMATIONCLASS_NRPPA},
	}
	raw, err := Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"globalRanNodeList":[{"gNbId":{"bitLength":22,"gNBValue":"000001"},"plmnId":{"mcc":"001","mnc":"01"}}],"n2Information":{"n2InformationClass":"NRPPa"}}`
	if string(raw) != want {
		t.Fatalf("encoded %s\nwant    %s", raw, want)
	}
}

// Client and server agree on HTTP/2 over cleartext with prior knowledge
// (TS 29.500 clause 5.2.1), and errors come back as RemoteError.
func TestHTTP2ClientAndServer(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ok", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]any{"proto": r.Proto})
	})
	mux.HandleFunc("GET /fail", func(w http.ResponseWriter, _ *http.Request) {
		WriteProblem(w, &Problem{Status: http.StatusForbidden, Cause: "POSITIONING_DENIED"})
	})
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(listener.Addr().String(), mux, slog.New(slog.NewTextHandler(io.Discard, nil)))
	go func() {
		if serveErr := server.Serve(listener); !errors.Is(serveErr, http.ErrServerClosed) {
			t.Error(serveErr)
		}
	}()
	t.Cleanup(func() { _ = server.Close() })

	client := NewClient(nil)
	base := "http://" + listener.Addr().String()
	var answer struct{ Proto string }
	if okErr := Do(t.Context(), client, http.MethodGet, base+"/ok", "", nil, &answer); okErr != nil {
		t.Fatal(okErr)
	}
	if answer.Proto != "HTTP/2.0" {
		t.Fatalf("server saw %s", answer.Proto)
	}
	err = Do(t.Context(), client, http.MethodGet, base+"/fail", "", nil, nil)
	if Cause(err) != "POSITIONING_DENIED" || Unreached(err) {
		t.Fatalf("err %v", err)
	}
	if err = Do(t.Context(), client, http.MethodGet, "http://127.0.0.1:1/", "", nil, nil); !Unreached(err) {
		t.Fatalf("closed port: %v", err)
	}
}

func TestClientTLSWithCA(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.WriteString(w, r.Proto); err != nil {
			t.Error(err)
		}
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	ca := filepath.Join(t.TempDir(), "ca.pem")
	block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
	if err := os.WriteFile(ca, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	// System roots do not know the test CA.
	sys, err := ClientTLS("")
	if err != nil {
		t.Fatal(err)
	}
	if resp, getErr := get(NewClient(sys), srv.URL); getErr == nil {
		if cerr := resp.Body.Close(); cerr != nil {
			t.Error(cerr)
		}
		t.Fatal("unknown CA accepted")
	}

	withCA, err := ClientTLS(ca)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := get(NewClient(withCA), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "HTTP/2.0" {
		t.Fatalf("protocol %q, want HTTP/2.0", body)
	}

	if _, err := ClientTLS(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("missing CA file accepted")
	}
	if err := os.WriteFile(ca, []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ClientTLS(ca); err == nil {
		t.Fatal("CA file without certificate accepted")
	}
}

func get(c *http.Client, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, err
	}
	return c.Do(req)
}

func TestProblemHandlerUnmatchedRoutes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /nlmf-loc/v1/determine-location", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(ProblemHandler(mux))
	defer srv.Close()
	for _, tc := range []struct {
		method, path string
		status       int
		allow, cause string
	}{
		{http.MethodPost, "/nlmf-loc/v1/determine-location", http.StatusNoContent, "", ""},
		{http.MethodGet, "/nlmf-loc/v1/determine-location", http.StatusMethodNotAllowed, "POST", ""},
		{http.MethodPost, "/nlmf-loc/v1/nothing", http.StatusNotFound, "", "RESOURCE_URI_STRUCTURE_NOT_FOUND"},
	} {
		req, err := http.NewRequestWithContext(context.Background(), tc.method, srv.URL+tc.path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		if cerr := resp.Body.Close(); cerr != nil {
			t.Error(cerr)
		}
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.status || resp.Header.Get("Allow") != tc.allow {
			t.Errorf("%s %s: %d allow %q", tc.method, tc.path, resp.StatusCode, resp.Header.Get("Allow"))
		}
		if tc.status >= 400 {
			if resp.Header.Get("Content-Type") != ContentProblemJSON || !strings.Contains(string(body), `"status":`) {
				t.Errorf("%s %s: %s %s", tc.method, tc.path, resp.Header.Get("Content-Type"), body)
			}
			if tc.cause != "" && !strings.Contains(string(body), tc.cause) {
				t.Errorf("%s %s: body %s", tc.method, tc.path, body)
			}
		}
	}
}
