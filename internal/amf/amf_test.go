// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package amf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
)

const (
	lmfID = "6f1d2b9a-4c3e-4f7a-9b21-5d8e0c7a1f42"
	amfID = "amf-1"
)

type staticResolver struct {
	root      string
	forgotten []string
}

func (r *staticResolver) AmfApiRoot(context.Context, string) (string, error) { return r.root, nil }
func (r *staticResolver) ForgetAmf(id string)                                { r.forgotten = append(r.forgotten, id) }

type request struct {
	path string
	json map[string]any
	msg  *sbi.Message
}

func fakeAmf(t *testing.T, status int, answer string) (*httptest.Server, chan request) {
	t.Helper()
	got := make(chan request, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg, problem := sbi.ReadMessage(r)
		if problem != nil {
			t.Errorf("AMF could not read the request: %v", problem)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var body map[string]any
		if err := json.Unmarshal(msg.JSON, &body); err != nil {
			t.Error(err)
		}
		got <- request{path: r.URL.Path, json: body, msg: msg}
		w.Header().Set("Content-Type", sbi.ContentJSON)
		w.WriteHeader(status)
		if _, err := w.Write([]byte(answer)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func field(m map[string]any, path ...string) any {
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

// TS 29.518 clause 6.1.6.2.25: N1 message class LPP, the binary referenced
// by contentId, the LMF instance ID in nfId and the LCS correlation ID.
func TestSendLpp(t *testing.T) {
	srv, got := fakeAmf(t, http.StatusOK, `{"cause":"N1_N2_TRANSFER_INITIATED"}`)
	c := NewClient(srv.Client(), &staticResolver{root: srv.URL}, lmfID)
	err := c.SendLpp(context.Background(), Transfer{AmfInstanceID: amfID, UeContextID: "imsi-001010000000001", CorrelationID: "corr-1"}, []byte{0x92, 0x02})
	if err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.path != "/namf-comm/v1/ue-contexts/imsi-001010000000001/n1-n2-messages" {
		t.Fatalf("path %s", r.path)
	}
	if field(r.json, "n1MessageContainer", "n1MessageClass") != "LPP" || field(r.json, "n1MessageContainer", "nfId") != lmfID ||
		field(r.json, "lcsCorrelationId") != "corr-1" || r.json["n2InfoContainer"] != nil {
		t.Fatalf("json %v", r.json)
	}
	ref := field(r.json, "n1MessageContainer", "n1MessageContent", "contentId").(string)
	if data, ok := r.msg.Binary(ref); !ok || !bytes.Equal(data, []byte{0x92, 0x02}) || r.msg.Parts[ref].ContentType != sbi.ContentNAS {
		t.Fatalf("part %q %v", ref, r.msg.Parts)
	}
}

// TS 29.518 clause 6.1.6.2.29: N2 class NRPPa with nfId and an NRPPA_PDU.
func TestSendNrppa(t *testing.T) {
	srv, got := fakeAmf(t, http.StatusOK, `{"cause":"N1_N2_TRANSFER_INITIATED"}`)
	c := NewClient(srv.Client(), &staticResolver{root: srv.URL}, lmfID)
	if err := c.SendNrppa(context.Background(), Transfer{AmfInstanceID: amfID, UeContextID: "corr-2", CorrelationID: "corr-2"}, []byte{0x00, 0x09}); err != nil {
		t.Fatal(err)
	}
	r := <-got
	info := field(r.json, "n2InfoContainer").(map[string]any)
	if info["n2InformationClass"] != "NRPPa" || field(info, "nrppaInfo", "nfId") != lmfID || field(info, "nrppaInfo", "nrppaPdu", "ngapIeType") != "NRPPA_PDU" {
		t.Fatalf("n2InfoContainer %v", info)
	}
	ref := field(info, "nrppaInfo", "nrppaPdu", "ngapData", "contentId").(string)
	if data, ok := r.msg.Binary(ref); !ok || !bytes.Equal(data, []byte{0x00, 0x09}) || r.msg.Parts[ref].ContentType != sbi.ContentNGAP {
		t.Fatalf("part %q", ref)
	}
}

func TestSendNonUeNrppa(t *testing.T) {
	srv, got := fakeAmf(t, http.StatusOK, `{"result":"N2_INFO_TRANSFER_INITIATED"}`)
	c := NewClient(srv.Client(), &staticResolver{root: srv.URL}, lmfID)
	gnb := models.GlobalRanNodeId{PlmnId: models.PlmnId{Mcc: "001", Mnc: "01"}, GNbId: &models.GNbId{BitLength: 22, GNBValue: "000001"}}
	if err := c.SendNonUeNrppa(context.Background(), amfID, []models.GlobalRanNodeId{gnb}, []byte{0x40}); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.path != "/namf-comm/v1/non-ue-n2-messages/transfer" || field(r.json, "n2Information", "n2InformationClass") != "NRPPa" {
		t.Fatalf("%s %v", r.path, r.json)
	}
	nodes := r.json["globalRanNodeList"].([]any)
	if field(nodes[0].(map[string]any), "gNbId", "gNBValue") != "000001" {
		t.Fatalf("globalRanNodeList %v", nodes)
	}
}

func TestTransferAnswers(t *testing.T) {
	srv, _ := fakeAmf(t, http.StatusAccepted, `{"cause":"ATTEMPTING_TO_REACH_UE"}`)
	c := NewClient(srv.Client(), &staticResolver{root: srv.URL}, lmfID)
	if err := c.SendLpp(context.Background(), Transfer{AmfInstanceID: amfID, UeContextID: "u"}, []byte{1}); !errors.Is(err, ErrAttemptingToReachUE) {
		t.Fatalf("202: %v", err)
	}
	srv403, _ := fakeAmf(t, http.StatusForbidden, `{"status":403,"cause":"UE_WITHOUT_N1_LPP_SUPPORT"}`)
	c = NewClient(srv403.Client(), &staticResolver{root: srv403.URL}, lmfID)
	if err := c.SendLpp(context.Background(), Transfer{AmfInstanceID: amfID, UeContextID: "u"}, []byte{1}); sbi.Cause(err) != "UE_WITHOUT_N1_LPP_SUPPORT" {
		t.Fatalf("403: %v", err)
	}
	resolver := &staticResolver{root: "http://127.0.0.1:1"}
	c = NewClient(http.DefaultClient, resolver, lmfID)
	if err := c.SendLpp(context.Background(), Transfer{AmfInstanceID: "amf-9", UeContextID: "u"}, []byte{1}); err == nil || len(resolver.forgotten) != 1 {
		t.Fatalf("unreachable AMF: %v %v", err, resolver.forgotten)
	}
}

// TS 29.518 clause 6.1.6.2.33: class NRPPa, the callback URI and the LMF
// instance ID; the AMF answers 201 with the subscription ID.
func TestSubscribeNonUeNrppa(t *testing.T) {
	srv, got := fakeAmf(t, http.StatusCreated, `{"n2NotifySubscriptionId":"7"}`)
	c := NewClient(srv.Client(), &staticResolver{root: srv.URL}, lmfID)
	id, err := c.SubscribeNonUeNrppa(context.Background(), amfID, "http://lmf:29572/nlmf-callback/v1/n2-info-notify")
	if err != nil || id != "7" {
		t.Fatalf("id %q err %v", id, err)
	}
	r := <-got
	if r.path != "/namf-comm/v1/non-ue-n2-messages/subscriptions" || field(r.json, "n2InformationClass") != string(models.N2INFORMATIONCLASS_NRPPA) ||
		field(r.json, "nfId") != lmfID || field(r.json, "n2NotifyCallbackUri") != "http://lmf:29572/nlmf-callback/v1/n2-info-notify" {
		t.Errorf("request %s %v", r.path, r.json)
	}
}

func TestSubscribeNonUeNrppaWithoutID(t *testing.T) {
	srv, _ := fakeAmf(t, http.StatusCreated, `{}`)
	c := NewClient(srv.Client(), &staticResolver{root: srv.URL}, lmfID)
	if _, err := c.SubscribeNonUeNrppa(context.Background(), amfID, "http://lmf/cb"); err == nil {
		t.Error("no error for an answer without subscription ID")
	}
}
