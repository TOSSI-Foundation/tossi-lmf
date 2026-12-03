// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package location serves Nlmf_Location (TS 29.572 clause 5.2) and receives
// the N1 and N2 notifications the AMF sends for location sessions (TS 29.518
// clauses 5.2.2.3.5, 5.2.2.3.6 and 5.2.2.4.4).
package location

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/amf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
	"github.com/google/uuid"
)

// Paths of the Nlmf_Location custom operations (TS 29.572 clause 6.1.4).
const (
	APIBase            = "/nlmf-loc/v1"
	DetermineLocation  = APIBase + "/determine-location"
	CancelLocationPath = APIBase + "/cancel-location"
)

// Application errors of TS 29.572 table 6.1.7.3-1.
const (
	CausePositioningDenied      = "POSITIONING_DENIED"
	CauseUnspecified            = "UNSPECIFIED"
	CauseUnsupportedByUE        = "UNSUPPORTED_BY_UE"
	CauseLocationSessionUnknown = "LOCATION_SESSION_UNKNOWN"
	CausePositioningFailed      = "POSITIONING_FAILED"
	CauseUnsupportedEventType   = "UNSUPPORTED_EVENT_TYPE"
	CauseUnreachableUser        = "UNREACHABLE_USER"
)

// Response time classes (TS 23.273 clause 4.1a): how long the LMF may spend
// when the consumer gives no maximum response time.
const (
	lowDelayBudget = 8 * time.Second
)

// Service is the Nlmf_Location producer.
type Service struct {
	cfg      *config.Config
	sessions *Sessions
	amf      *amf.Client
	log      *slog.Logger
	now      func() time.Time
	// NRPPa transaction IDs and LMF UE measurement IDs (TS 38.455 clauses
	// 9.2.17 and 9.2.4) are allocated from these counters.
	transactionID atomic.Uint32
	measurementID atomic.Uint32
	// NonUeNrppa receives uplink non UE associated NRPPa PDUs (TS 29.518
	// clause 5.2.2.4.4), e.g. TRP information answers. By default they go
	// to the uplink procedure waiting for their transaction ID.
	NonUeNrppa func(Nrppa)
	uplink     uplinkState
	ntn        ntnState
}

// NewService returns the service.
func NewService(c *config.Config, amfClient *amf.Client, log *slog.Logger) *Service {
	s := &Service{cfg: c, sessions: NewSessions(), amf: amfClient, log: log, now: time.Now}
	s.ntnInit()
	s.NonUeNrppa = func(n Nrppa) {
		if !s.uplink.inbox.route(n) {
			log.Info("non UE associated NRPPa received, no procedure waits for it", "bytes", len(n.PDU), "ranNode", nodeKey(n.RanNode))
		}
	}
	return s
}

// Sessions returns the session table.
func (s *Service) Sessions() *Sessions { return s.sessions }

// Routes registers the handlers.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+DetermineLocation, s.handleDetermineLocation)
	mux.HandleFunc("POST "+CancelLocationPath, s.handleCancelLocation)
	mux.HandleFunc("POST "+nrf.N1NotifyPath, s.handleN1Notify)
	mux.HandleFunc("POST "+nrf.N2NotifyPath, s.handleN2Notify)
}

// handleDetermineLocation serves DetermineLocation (TS 29.572 clause
// 5.2.2.2). The body is JSON, or multipart when an MO-LR carries LPP
// messages (clause 6.1.2.4).
func (s *Service) handleDetermineLocation(w http.ResponseWriter, r *http.Request) {
	msg, problem := sbi.ReadMessage(r)
	if problem != nil {
		sbi.WriteProblem(w, problem)
		return
	}
	var input models.InputData
	if err := json.Unmarshal(msg.JSON, &input); err != nil {
		sbi.WriteProblem(w, sbi.InvalidMsgFormat(err.Error()))
		return
	}
	result, problem := s.Determine(r.Context(), &input)
	if problem != nil {
		s.log.Info("DetermineLocation failed", "correlationId", input.GetCorrelationID(), "status", problem.Status, "cause", problem.Cause, "detail", problem.Detail)
		sbi.WriteProblem(w, problem)
		return
	}
	sbi.WriteJSON(w, http.StatusOK, result)
}

// Determine runs one DetermineLocation request.
func (s *Service) Determine(ctx context.Context, input *models.InputData) (*models.LocationDataExt, *sbi.Problem) {
	// Deferred (periodic or triggered) location and MO-LR assistance data
	// are not provided by this LMF.
	if input.LdrType != nil {
		return nil, &sbi.Problem{Status: http.StatusNotImplemented, Cause: CauseUnsupportedEventType, Detail: "deferred location " + string(*input.LdrType) + " not supported"}
	}
	if input.GetUeLocationServiceInd() == models.UELOCATIONSERVICEIND_LOCATION_ASSISTANCE_DATA {
		return nil, &sbi.Problem{Status: http.StatusForbidden, Cause: CauseUnspecified, Detail: "location assistance data not supported"}
	}

	correlationID := input.GetCorrelationID()
	if correlationID == "" {
		correlationID = uuid.NewString()
	}
	ctx, cancel := context.WithTimeout(ctx, s.budget(input))
	defer cancel()
	session, err := s.sessions.Open(ctx, correlationID, input.GetAmfId(), input.GetSupi())
	if err != nil {
		return nil, &sbi.Problem{Status: http.StatusForbidden, Cause: CauseUnspecified, Detail: err.Error()}
	}
	defer s.sessions.Close(session)
	log := s.log.With("correlationId", correlationID, "supi", input.GetSupi())

	if at, ok := input.GetScheduledLocTimeOk(); ok {
		if wait := at.Sub(s.now()); wait > 0 {
			select {
			case <-time.After(wait):
			case <-session.Context().Done():
				return nil, endProblem(session.Context())
			}
		}
	}

	estimate, usages, servingCell, err := s.position(session, input)
	if err != nil {
		if errors.Is(context.Cause(session.Context()), ErrCancelled) {
			return nil, endProblem(session.Context())
		}
		return nil, &sbi.Problem{Status: http.StatusInternalServerError, Cause: CausePositioningFailed, Detail: err.Error()}
	}

	qos := input.GetLocationQoS()
	shape, err := gad.Shape(estimate, input.SupportedGADShapes, qos.GetVerticalRequested())
	if err != nil {
		return nil, &sbi.Problem{Status: http.StatusInternalServerError, Cause: CausePositioningFailed, Detail: err.Error()}
	}
	result := models.LocationDataExt{LocationEstimate: shape, PositioningDataList: usages}
	now := s.now().UTC()
	result.SetTimestampOfLocationEstimate(now)
	if servingCell != nil {
		result.SetNcgi(*servingCell)
	}
	if shape.PointAltitudeUncertainty != nil {
		result.SetAltitude(shape.PointAltitudeUncertainty.GetAltitude())
	} else if shape.PointAltitude != nil {
		result.SetAltitude(shape.PointAltitude.GetAltitude())
	}
	if indicator, ok := fulfilment(qos, shape); ok {
		result.SetAccuracyFulfilmentIndicator(indicator)
	}
	log.Info("location determined", "method", usages[len(usages)-1].Method, "shape", shapeName(shape))
	return &result, nil
}

// budget is the time the LMF may spend: the maximum response time given by
// the consumer, else one derived from the response time class, never more
// than the configured bound.
func (s *Service) budget(input *models.InputData) time.Duration {
	limit := s.cfg.MaxResponseTime()
	if seconds, ok := input.GetMaxRespTimeOk(); ok && *seconds > 0 {
		return min(time.Duration(*seconds)*time.Second, limit)
	}
	qos := input.GetLocationQoS()
	if qos.GetResponseTime() == models.RESPONSETIME_LOW_DELAY || qos.GetResponseTime() == models.RESPONSETIME_NO_DELAY {
		return min(lowDelayBudget, limit)
	}
	return limit
}

// fulfilment compares the achieved uncertainty with the requested accuracy
// (TS 29.572 clause 6.1.6.3.8). It reports false when no accuracy was asked.
func fulfilment(qos models.LocationQoS, shape models.GeographicArea) (models.AccuracyFulfilmentIndicator, bool) {
	h, hasH := qos.GetHAccuracyOk()
	v, hasV := qos.GetVAccuracyOk()
	wantV := hasV && qos.GetVerticalRequested()
	if !hasH && !wantV {
		return "", false
	}
	met := true
	if hasH {
		radius := gad.Radius(shape)
		met = radius >= 0 && radius <= float64(*h)
	}
	if wantV {
		if shape.PointAltitudeUncertainty == nil {
			met = false
		} else {
			met = met && shape.PointAltitudeUncertainty.GetUncertaintyAltitude() <= *v
		}
	}
	if met {
		return models.ACCURACYFULFILMENTINDICATOR_REQUESTED_ACCURACY_FULFILLED, true
	}
	return models.ACCURACYFULFILMENTINDICATOR_REQUESTED_ACCURACY_NOT_FULFILLED, true
}

func endProblem(ctx context.Context) *sbi.Problem {
	if errors.Is(context.Cause(ctx), ErrCancelled) {
		return &sbi.Problem{Status: http.StatusInternalServerError, Cause: CausePositioningFailed, Detail: "location cancelled"}
	}
	return &sbi.Problem{Status: http.StatusInternalServerError, Cause: CausePositioningFailed, Detail: "no position within the response time"}
}

func shapeName(a models.GeographicArea) string {
	switch {
	case a.PointUncertaintyCircle != nil:
		return string(a.PointUncertaintyCircle.Shape)
	case a.PointUncertaintyEllipse != nil:
		return string(a.PointUncertaintyEllipse.Shape)
	case a.PointAltitudeUncertainty != nil:
		return string(a.PointAltitudeUncertainty.Shape)
	case a.PointAltitude != nil:
		return string(a.PointAltitude.Shape)
	case a.Point != nil:
		return string(a.Point.Shape)
	case a.EllipsoidArc != nil:
		return string(a.EllipsoidArc.Shape)
	}
	return "unknown"
}

// cancelLocData is CancelLocData of TS 29.572 clause 6.1.6.2.4 (Rel-18).
type cancelLocData struct {
	HgmlcCallBackURI  string `json:"hgmlcCallBackURI"`
	LdrReference      string `json:"ldrReference"`
	LcsCorrelationID  string `json:"lcsCorrelationID,omitempty"`
	SupportedFeatures string `json:"supportedFeatures,omitempty"`
}

// handleCancelLocation serves CancelLocation (TS 29.572 clause 5.2.2.4).
// With an LCS correlation ID it ends the ongoing session (5GS to EPS
// mobility); periodic and triggered sessions do not exist in this LMF, so
// an LDR reference alone names no session.
func (s *Service) handleCancelLocation(w http.ResponseWriter, r *http.Request) {
	var data cancelLocData
	if problem := sbi.ReadJSON(r, &data); problem != nil {
		sbi.WriteProblem(w, problem)
		return
	}
	switch {
	case data.HgmlcCallBackURI == "":
		sbi.WriteProblem(w, sbi.MandatoryIEMissing("hgmlcCallBackURI"))
		return
	case data.LdrReference == "":
		sbi.WriteProblem(w, sbi.MandatoryIEMissing("ldrReference"))
		return
	}
	if data.LcsCorrelationID != "" && s.sessions.Cancel(data.LcsCorrelationID) {
		s.log.Info("location cancelled", "correlationId", data.LcsCorrelationID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	sbi.WriteProblem(w, &sbi.Problem{Status: http.StatusForbidden, Cause: CauseLocationSessionUnknown, Detail: "no location session for the request"})
}

// handleN1Notify receives N1MessageNotify with an uplink LPP message (TS
// 29.518 clause 5.2.2.3.5.3).
func (s *Service) handleN1Notify(w http.ResponseWriter, r *http.Request) {
	msg, problem := sbi.ReadMessage(r)
	if problem != nil {
		sbi.WriteProblem(w, problem)
		return
	}
	var n models.N1MessageNotification
	if err := json.Unmarshal(msg.JSON, &n); err != nil {
		sbi.WriteProblem(w, sbi.InvalidMsgFormat(err.Error()))
		return
	}
	if n.N1MessageContainer.N1MessageClass != models.N1MESSAGECLASS_LPP {
		sbi.WriteProblem(w, &sbi.Problem{Status: http.StatusBadRequest, Cause: "MANDATORY_IE_INCORRECT", Detail: "n1MessageClass is not LPP"})
		return
	}
	if n.GetLcsCorrelationId() == "" {
		sbi.WriteProblem(w, sbi.MandatoryIEMissing("lcsCorrelationId"))
		return
	}
	lpp, ok := msg.Binary(n.N1MessageContainer.N1MessageContent.ContentId)
	if !ok {
		sbi.WriteProblem(w, sbi.MandatoryIEMissing("n1MessageContainer/n1MessageContent"))
		return
	}
	session := s.sessions.Get(n.GetLcsCorrelationId())
	if session == nil {
		sbi.WriteProblem(w, &sbi.Problem{Status: http.StatusNotFound, Cause: "CONTEXT_NOT_FOUND", Detail: "no location session " + n.GetLcsCorrelationId()})
		return
	}
	if !deliver(session.lpp, lpp) {
		s.log.Warn("LPP queue full, message dropped", "correlationId", session.CorrelationID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleN2Notify receives N2InfoNotify (UE associated, with an LCS
// correlation ID, TS 29.518 clause 5.2.2.3.6.3) and NonUeN2InfoNotify (TS
// 29.518 clause 5.2.2.4.4.2) carrying NRPPa.
func (s *Service) handleN2Notify(w http.ResponseWriter, r *http.Request) {
	msg, problem := sbi.ReadMessage(r)
	if problem != nil {
		sbi.WriteProblem(w, problem)
		return
	}
	var n models.N2InformationNotification
	if err := json.Unmarshal(msg.JSON, &n); err != nil {
		sbi.WriteProblem(w, sbi.InvalidMsgFormat(err.Error()))
		return
	}
	container := n.N2InfoContainer
	if container == nil || container.N2InformationClass != models.N2INFORMATIONCLASS_NRPPA || container.NrppaInfo == nil {
		sbi.WriteProblem(w, sbi.MandatoryIEMissing("n2InfoContainer/nrppaInfo"))
		return
	}
	if container.NrppaInfo.NfId != "" && container.NrppaInfo.NfId != s.cfg.NfInstanceID {
		s.log.Warn("NRPPa notification for another LMF", "nfId", container.NrppaInfo.NfId)
	}
	pdu, ok := msg.Binary(container.NrppaInfo.NrppaPdu.NgapData.ContentId)
	if !ok {
		sbi.WriteProblem(w, sbi.MandatoryIEMissing("n2InfoContainer/nrppaInfo/nrppaPdu"))
		return
	}
	nrppa := Nrppa{PDU: pdu, RanNode: n.RanNodeId.Get()}
	correlationID := n.GetLcsCorrelationId()
	if correlationID == "" {
		s.NonUeNrppa(nrppa)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	session := s.sessions.Get(correlationID)
	if session == nil {
		sbi.WriteProblem(w, &sbi.Problem{Status: http.StatusNotFound, Cause: "CONTEXT_NOT_FOUND", Detail: "no location session " + correlationID})
		return
	}
	if !deliver(session.nrppa, nrppa) {
		s.log.Warn("NRPPa queue full, PDU dropped", "correlationId", correlationID)
	}
	w.WriteHeader(http.StatusNoContent)
}
