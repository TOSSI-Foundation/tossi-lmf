// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package amf is the LMF side of Namf_Communication (TS 29.518): it carries
// LPP to the UE and NRPPa to the NG-RAN through the AMF.
package amf

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
)

// Content-IDs of the binary parts sent by the LMF.
const (
	contentIDLpp   = "lpp"
	contentIDNrppa = "nrppa"
)

// Resolver gives the namf-comm apiRoot of an AMF instance.
type Resolver interface {
	AmfApiRoot(ctx context.Context, amfInstanceID string) (string, error)
	ForgetAmf(amfInstanceID string)
}

// Client sends Namf_Communication requests.
type Client struct {
	http          *http.Client
	resolver      Resolver
	lmfInstanceID string
}

// NewClient returns a client. lmfInstanceID is put in nfId so the AMF can
// build the Routing ID and route answers back (TS 29.518 clause 6.1.6.2.29).
func NewClient(httpClient *http.Client, resolver Resolver, lmfInstanceID string) *Client {
	return &Client{http: httpClient, resolver: resolver, lmfInstanceID: lmfInstanceID}
}

// Transfer names the UE and the location session of a UE associated
// transfer.
type Transfer struct {
	AmfInstanceID string
	// UeContextID is the SUPI, or the LCS correlation ID when the SUPI is
	// not known (TS 29.518 clause 6.1.3.5.2).
	UeContextID   string
	CorrelationID string
}

// ErrAttemptingToReachUE means the AMF accepted the transfer and is paging
// the UE (TS 29.518 clause 5.2.2.3.1.2, 202 Accepted).
var ErrAttemptingToReachUE = errors.New("AMF is attempting to reach the UE")

// SendLpp sends an LPP message to the UE in an N1N2MessageTransfer with N1
// message class LPP (TS 29.518 clause 5.2.2.3.1, TS 23.273 clause 6.11.1).
func (c *Client) SendLpp(ctx context.Context, t Transfer, lpp []byte) error {
	data := models.N1N2MessageTransferReqData{
		N1MessageContainer: &models.N1MessageContainer{
			N1MessageClass:   models.N1MESSAGECLASS_LPP,
			N1MessageContent: models.RefToBinaryData{ContentId: contentIDLpp},
		},
	}
	data.N1MessageContainer.SetNfId(c.lmfInstanceID)
	return c.n1n2(ctx, t, data, sbi.Part{ContentID: contentIDLpp, ContentType: sbi.ContentNAS, Data: lpp})
}

// SendNrppa sends a UE associated NRPPa PDU to the serving NG-RAN node in an
// N1N2MessageTransfer with N2 information class NRPPa (TS 29.518 clause
// 5.2.2.3.1, TS 23.273 clause 6.11.2).
func (c *Client) SendNrppa(ctx context.Context, t Transfer, nrppa []byte) error {
	data := models.N1N2MessageTransferReqData{N2InfoContainer: nrppaContainer(c.lmfInstanceID)}
	return c.n1n2(ctx, t, data, sbi.Part{ContentID: contentIDNrppa, ContentType: sbi.ContentNGAP, Data: nrppa})
}

func nrppaContainer(lmfInstanceID string) *models.N2InfoContainer {
	ieType := models.NGAPIETYPE_NRPPA_PDU
	return &models.N2InfoContainer{
		N2InformationClass: models.N2INFORMATIONCLASS_NRPPA,
		NrppaInfo: &models.NrppaInformation{
			NfId: lmfInstanceID,
			NrppaPdu: models.N2InfoContent{
				NgapIeType: &ieType,
				NgapData:   models.RefToBinaryData{ContentId: contentIDNrppa},
			},
		},
	}
}

func (c *Client) n1n2(ctx context.Context, t Transfer, data models.N1N2MessageTransferReqData, part sbi.Part) error {
	if t.CorrelationID != "" {
		data.SetLcsCorrelationId(t.CorrelationID)
	}
	root, err := sbi.Marshal(data)
	if err != nil {
		return err
	}
	body, contentType, err := sbi.EncodeMultipart(root, part)
	if err != nil {
		return err
	}
	apiRoot, err := c.resolver.AmfApiRoot(ctx, t.AmfInstanceID)
	if err != nil {
		return err
	}
	uri := apiRoot + "/namf-comm/v1/ue-contexts/" + url.PathEscape(t.UeContextID) + "/n1-n2-messages"
	var answer models.N1N2MessageTransferRspData
	if err := sbi.Do(ctx, c.http, http.MethodPost, uri, contentType, body, &answer); err != nil {
		if sbi.Unreached(err) {
			c.resolver.ForgetAmf(t.AmfInstanceID)
		}
		return fmt.Errorf("N1N2MessageTransfer: %w", err)
	}
	switch answer.Cause {
	case models.N1N2MESSAGETRANSFERCAUSE_N1_N2_TRANSFER_INITIATED:
		return nil
	case models.N1N2MESSAGETRANSFERCAUSE_ATTEMPTING_TO_REACH_UE:
		return ErrAttemptingToReachUE
	}
	return fmt.Errorf("N1N2MessageTransfer: cause %q", answer.Cause)
}

// SendNonUeNrppa sends a non UE associated NRPPa PDU to NG-RAN nodes in a
// NonUeN2MessageTransfer (TS 29.518 clause 5.2.2.4.1, TS 23.273 clause
// 6.11.3). An empty node list asks the AMF for every connected node.
func (c *Client) SendNonUeNrppa(ctx context.Context, amfInstanceID string, nodes []models.GlobalRanNodeId, nrppa []byte) error {
	data := models.N2InformationTransferReqData{
		GlobalRanNodeList: nodes,
		N2Information:     *nrppaContainer(c.lmfInstanceID),
	}
	root, err := sbi.Marshal(data)
	if err != nil {
		return err
	}
	body, contentType, err := sbi.EncodeMultipart(root, sbi.Part{ContentID: contentIDNrppa, ContentType: sbi.ContentNGAP, Data: nrppa})
	if err != nil {
		return err
	}
	apiRoot, err := c.resolver.AmfApiRoot(ctx, amfInstanceID)
	if err != nil {
		return err
	}
	var answer models.N2InformationTransferRspData
	uri := apiRoot + "/namf-comm/v1/non-ue-n2-messages/transfer"
	if err := sbi.Do(ctx, c.http, http.MethodPost, uri, contentType, body, &answer); err != nil {
		if sbi.Unreached(err) {
			c.resolver.ForgetAmf(amfInstanceID)
		}
		return fmt.Errorf("NonUeN2MessageTransfer: %w", err)
	}
	if answer.Result != models.N2INFORMATIONTRANSFERRESULT_N2_INFO_TRANSFER_INITIATED {
		return fmt.Errorf("NonUeN2MessageTransfer: result %q", answer.Result)
	}
	return nil
}

// SubscribeNonUeNrppa subscribes the LMF to uplink non UE associated NRPPa
// at an AMF with NonUeN2InfoSubscribe (TS 29.518 clause 5.2.2.4.2), so the
// AMF sends it the gNB answers in NonUeN2InfoNotify at callbackURI. It
// returns the subscription ID.
func (c *Client) SubscribeNonUeNrppa(ctx context.Context, amfInstanceID, callbackURI string) (string, error) {
	data := models.NonUeN2InfoSubscriptionCreateData{
		N2InformationClass:  models.N2INFORMATIONCLASS_NRPPA,
		N2NotifyCallbackUri: callbackURI,
	}
	data.SetNfId(c.lmfInstanceID)
	body, err := sbi.Marshal(data)
	if err != nil {
		return "", err
	}
	apiRoot, err := c.resolver.AmfApiRoot(ctx, amfInstanceID)
	if err != nil {
		return "", err
	}
	var created models.NonUeN2InfoSubscriptionCreatedData
	uri := apiRoot + "/namf-comm/v1/non-ue-n2-messages/subscriptions"
	if err := sbi.Do(ctx, c.http, http.MethodPost, uri, sbi.ContentJSON, body, &created); err != nil {
		if sbi.Unreached(err) {
			c.resolver.ForgetAmf(amfInstanceID)
		}
		return "", fmt.Errorf("NonUeN2InfoSubscribe: %w", err)
	}
	if created.N2NotifySubscriptionId == "" {
		return "", errors.New("NonUeN2InfoSubscribe: no subscription ID")
	}
	return created.N2NotifySubscriptionId, nil
}

// UnsubscribeNonUeNrppa ends a subscription with NonUeN2InfoUnSubscribe
// (TS 29.518 clause 5.2.2.4.3).
func (c *Client) UnsubscribeNonUeNrppa(ctx context.Context, amfInstanceID, subscriptionID string) error {
	apiRoot, err := c.resolver.AmfApiRoot(ctx, amfInstanceID)
	if err != nil {
		return err
	}
	uri := apiRoot + "/namf-comm/v1/non-ue-n2-messages/subscriptions/" + url.PathEscape(subscriptionID)
	if err := sbi.Do(ctx, c.http, http.MethodDelete, uri, "", nil, nil); err != nil {
		return fmt.Errorf("NonUeN2InfoUnSubscribe: %w", err)
	}
	return nil
}
