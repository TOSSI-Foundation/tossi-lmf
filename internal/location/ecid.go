// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package location

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/amf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/cellid"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/ecid"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrppa"
)

// fallbackMargin is kept from the response time for the Cell ID answer
// when E-CID does not complete.
const fallbackMargin = 500 * time.Millisecond

// errorIndicationTimeout bounds sending an ERROR INDICATION.
const errorIndicationTimeout = 3 * time.Second

// position selects and runs the positioning methods (TS 38.305 clause 4.3,
// TS 23.273 clause 6.11). It returns the estimate, every method tried with
// its outcome, and the serving cell the estimate is based on.
func (s *Service) position(session *Session, input *models.InputData) (gad.Estimate, []models.PositioningMethodAndUsage, *models.Ncgi, error) {
	ncgi, hasNcgi := input.GetNcgiOk()
	var cellEstimate gad.Estimate
	cellErr := errors.New("serving NR cell not given by the AMF")
	if hasNcgi {
		cellEstimate, cellErr = cellid.Locate(s.cfg, *ncgi)
	}

	var usages []models.PositioningMethodAndUsage
	ntnCell := false
	if s.wantNTN(session, input, cellEstimate, cellErr) {
		ntnCell = true
		estimate, err := s.locateNTN(session, input)
		switch {
		case err == nil:
			return estimate, []models.PositioningMethodAndUsage{ntnUsage(models.USAGE_SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION)}, servingNcgi(ncgi, hasNcgi), nil
		case errors.Is(context.Cause(session.Context()), ErrCancelled):
			return gad.Estimate{}, nil, nil, err
		case !errors.Is(err, errNTNNotTried):
			s.log.Info("NTN Multi-RTT positioning failed", "correlationId", session.CorrelationID, "err", err)
			usages = append(usages, ntnUsage(models.USAGE_UNSUCCESS))
		}
	}
	// One satellite TRP cannot give UL-TDOA.
	if !ntnCell && s.wantUplink(session, input, cellEstimate, cellErr) {
		estimate, method, err := s.locateUplink(session)
		switch {
		case err == nil:
			return estimate, []models.PositioningMethodAndUsage{uplinkUsage(method, models.USAGE_SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION)}, servingNcgi(ncgi, hasNcgi), nil
		case errors.Is(context.Cause(session.Context()), ErrCancelled):
			return gad.Estimate{}, nil, nil, err
		case !errors.Is(err, errUplinkNotTried):
			s.log.Info("uplink positioning failed", "correlationId", session.CorrelationID, "err", err)
			for _, m := range s.uplinkMethods() {
				usages = append(usages, uplinkUsage(m, models.USAGE_UNSUCCESS))
			}
		}
	}
	// On a satellite cell E-CID gives the serving cell, as Cell ID does.
	if !ntnCell && s.wantECID(session, input, cellEstimate, cellErr) {
		estimate, cell, err := s.locateECID(session)
		if err == nil {
			return estimate, append(usages, ecidUsage(models.USAGE_SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION)), cell, nil
		}
		if errors.Is(context.Cause(session.Context()), ErrCancelled) {
			return gad.Estimate{}, nil, nil, err
		}
		s.log.Info("E-CID positioning failed", "correlationId", session.CorrelationID, "err", err)
		usages = append(usages, ecidUsage(models.USAGE_UNSUCCESS))
	}
	if cellErr != nil {
		return gad.Estimate{}, nil, nil, cellErr
	}
	return cellEstimate, append(usages, cellid.Usage()), ncgi, nil
}

// wantECID decides whether to ask the gNB for E-CID measurements: only when
// Cell ID cannot answer or misses the requested horizontal accuracy, and
// the consumer did not ask for an answer without delay.
func (s *Service) wantECID(session *Session, input *models.InputData, cell gad.Estimate, cellErr error) bool {
	if s.amf == nil || !s.cfg.Positioning.ECIDEnabled() || session.AmfInstanceID == "" {
		return false
	}
	qos := input.GetLocationQoS()
	if qos.GetResponseTime() == models.RESPONSETIME_NO_DELAY {
		return false
	}
	if cellErr != nil {
		return true
	}
	h, ok := qos.GetHAccuracyOk()
	return ok && gad.QuantizeHorizontal(cell.Horizontal) > float64(*h)
}

func servingNcgi(ncgi *models.Ncgi, ok bool) *models.Ncgi {
	if !ok {
		return nil
	}
	return ncgi
}

func ecidUsage(usage models.Usage) models.PositioningMethodAndUsage {
	return models.PositioningMethodAndUsage{Method: models.POSITIONINGMETHOD_NR_ECID, Mode: models.POSITIONINGMODE_CONVENTIONAL, Usage: usage}
}

// locateECID runs the E-CID Measurement Initiation procedure on demand (TS
// 38.455 clause 8.2.1) through the AMF and estimates the position.
func (s *Service) locateECID(session *Session) (gad.Estimate, *models.Ncgi, error) {
	ctx := session.Context()
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-fallbackMargin))
		defer cancel()
	}
	result, err := s.measureECID(ctx, session)
	if err != nil {
		return gad.Estimate{}, nil, err
	}
	estimate, technique, err := ecid.Estimate(s.cfg, result)
	if err != nil {
		return gad.Estimate{}, nil, err
	}
	cell := result.ServingCell
	ncgi := &models.Ncgi{PlmnId: models.PlmnId{Mcc: cell.PLMN.MCC(), Mnc: cell.PLMN.MNC()}, NrCellId: cell.NRCellHex()}
	s.log.Info("E-CID estimate", "correlationId", session.CorrelationID, "technique", technique, "measured", len(result.Measured))
	return estimate, ncgi, nil
}

func (s *Service) nextTransactionID() int {
	return int(s.transactionID.Add(1) % (nrppa.MaxTransactionID + 1))
}

func (s *Service) nextMeasurementID() int { return int(s.measurementID.Add(1)%nrppa.MaxMeasID) + 1 }

func (s *Service) measureECID(ctx context.Context, session *Session) (*nrppa.ECIDResult, error) {
	quantities := make([]nrppa.MeasurementQuantity, 0, len(s.cfg.Positioning.ECID.Quantities))
	for _, q := range s.cfg.Positioning.ECID.QuantityIndexes() {
		quantities = append(quantities, nrppa.MeasurementQuantity(q))
	}
	request := &nrppa.ECIDInitiationRequest{
		TransactionID: s.nextTransactionID(), LMFMeasurementID: s.nextMeasurementID(), Quantities: quantities,
	}
	pdu, err := request.Encode()
	if err != nil {
		return nil, err
	}
	transfer := amf.Transfer{AmfInstanceID: session.AmfInstanceID, UeContextID: session.UeContextID(), CorrelationID: session.CorrelationID}
	if err := s.amf.SendNrppa(ctx, transfer, pdu); err != nil && !errors.Is(err, amf.ErrAttemptingToReachUE) {
		return nil, fmt.Errorf("send E-CID measurement initiation: %w", err)
	}
	log := s.log.With("correlationId", session.CorrelationID, "transactionId", request.TransactionID, "lmfMeasurementId", request.LMFMeasurementID)
	log.Debug("E-CID measurement initiation sent")
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no E-CID answer: %w", context.Cause(ctx))
		case in := <-session.Nrppa():
			result, done, err := s.ecidAnswer(log, transfer, request, in.PDU)
			if done {
				return result, err
			}
		}
	}
}

// ecidAnswer handles one uplink NRPPa PDU while the E-CID procedure runs,
// following TS 38.413 clause 10 as TS 38.455 clause 10 applies it. done is
// false for a PDU that does not end the procedure.
func (s *Service) ecidAnswer(log *slog.Logger, transfer amf.Transfer, request *nrppa.ECIDInitiationRequest, raw []byte) (*nrppa.ECIDResult, bool, error) {
	pdu, err := nrppa.Decode(raw)
	if err != nil {
		// Transfer syntax error (clause 10.2).
		log.Warn("undecodable NRPPa PDU", "err", err)
		s.sendErrorIndication(transfer, &nrppa.ErrorIndication{Cause: &nrppa.Cause{Group: nrppa.CauseProtocol, Value: nrppa.CauseProtoTransferSyntaxError}})
		return nil, false, nil
	}
	message, notify, err := nrppa.ParseWithDiagnostics(pdu)
	if errors.Is(err, nrppa.ErrUnsupported) {
		log.Warn("unexpected NRPPa message", "type", pdu.Type, "procedureCode", pdu.ProcedureCode)
		if pdu.ProcedureCode != nrppa.ProcErrorIndication {
			s.sendErrorIndication(transfer, &nrppa.ErrorIndication{
				TransactionID: pdu.TransactionID,
				Cause:         &nrppa.Cause{Group: nrppa.CauseProtocol, Value: nrppa.CauseProtoMessageNotCompatible},
				Diagnostics:   nrppa.DiagnosticsFor(pdu, nil),
			})
		}
		return nil, false, nil
	}
	ours := pdu.TransactionID == request.TransactionID
	switch m := message.(type) {
	case *nrppa.ErrorIndication:
		if !ours {
			return nil, false, nil
		}
		cause := "none"
		if m.Cause != nil {
			cause = m.Cause.String()
		}
		return nil, true, fmt.Errorf("gNB sent error indication, cause %s", cause)
	case *nrppa.ECIDInitiationFailure:
		if !ours && m.LMFMeasurementID != request.LMFMeasurementID {
			return nil, false, nil
		}
		return nil, true, fmt.Errorf("E-CID measurement initiation failure, cause %s", m.Cause)
	case *nrppa.ECIDInitiationResponse:
		if !ours && m.LMFMeasurementID != request.LMFMeasurementID {
			return nil, false, nil
		}
		if err != nil {
			// A reject IE not comprehended or missing in a response ends the
			// procedure with local error handling (clause 10.3.4.2).
			return nil, true, fmt.Errorf("E-CID response not comprehended: %w", err)
		}
		if len(notify) > 0 {
			s.sendErrorIndication(transfer, &nrppa.ErrorIndication{
				TransactionID: pdu.TransactionID,
				Cause:         &nrppa.Cause{Group: nrppa.CauseProtocol, Value: nrppa.CauseProtoAbstractSyntaxErrorIgnore},
				Diagnostics:   nrppa.DiagnosticsFor(pdu, notify),
			})
		}
		if m.Result == nil {
			return nil, true, errors.New("E-CID response without measurement result")
		}
		return m.Result, true, nil
	}
	log.Debug("NRPPa message ignored during E-CID", "type", fmt.Sprintf("%T", message))
	return nil, false, nil
}

// sendErrorIndication sends an ERROR INDICATION to the gNB without holding
// up the procedure.
func (s *Service) sendErrorIndication(transfer amf.Transfer, m *nrppa.ErrorIndication) {
	pdu, err := m.Encode()
	if err != nil {
		s.log.Warn("encode error indication", "err", err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), errorIndicationTimeout)
		defer cancel()
		if err := s.amf.SendNrppa(ctx, transfer, pdu); err != nil && !errors.Is(err, amf.ErrAttemptingToReachUE) {
			s.log.Warn("send error indication", "err", err)
		}
	}()
}
