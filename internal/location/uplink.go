// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package location

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/amf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrppa"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/uplink"
)

// Uplink positioning (TS 38.305 clauses 8.13.3 and 8.14.3, TS 23.273 clause
// 6.11.2 and 6.11.3): the LMF learns the TRPs of the gNBs (TRP information
// exchange, non UE associated), gets the UE's SRS configuration from the
// serving gNB (positioning information exchange, UE associated), activates
// the SRS when it is not periodic, asks every gNB with known TRPs to
// measure it (measurement, non UE associated) and solves the position.

// errUplinkNotTried means the uplink methods were not started (too few
// TRPs with a known position): nothing is reported for them.
var errUplinkNotTried = errors.New("uplink positioning not started")

// ecidReserve is kept from the response time for E-CID after a failed
// uplink attempt.
const ecidReserve = 2 * time.Second

// trpQuietPeriod is how long the LMF keeps collecting TRP information
// answers after the last one: the request goes to every gNB of the AMF and
// the LMF does not know how many answer.
const trpQuietPeriod = 400 * time.Millisecond

// trpRequestTimeout bounds a TRP information exchange.
const trpRequestTimeout = 3 * time.Second

// nonUeInbox routes uplink non UE associated NRPPa PDUs to the procedure
// waiting for their transaction ID.
type nonUeInbox struct {
	mu      sync.Mutex
	waiters map[int]chan Nrppa
}

func (b *nonUeInbox) wait(transactionID int) (<-chan Nrppa, func()) {
	ch := make(chan Nrppa, inboxDepth)
	b.mu.Lock()
	if b.waiters == nil {
		b.waiters = map[int]chan Nrppa{}
	}
	b.waiters[transactionID] = ch
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if b.waiters[transactionID] == ch {
			delete(b.waiters, transactionID)
		}
		b.mu.Unlock()
	}
}

// route delivers a PDU to its waiter. It reports false when none waits.
func (b *nonUeInbox) route(n Nrppa) bool {
	p, err := nrppa.Decode(n.PDU)
	if err != nil && !errors.Is(err, nrppa.ErrNotContainer) {
		return false
	}
	b.mu.Lock()
	ch, ok := b.waiters[p.TransactionID]
	b.mu.Unlock()
	return ok && deliver(ch, n)
}

// placedTRP is a TRP of a gNB with its antenna position.
type placedTRP struct {
	node      models.GlobalRanNodeId
	trp       nrppa.TRP
	lat, lon  float64
	alt       *float64 // antenna altitude in metres, when known
	cellRange float64  // cell radius in metres, for single bearing sectors
	cellID    string   // configured NR cell identity, for logs
	offsetNs  float64  // receive timing calibration
}

// key names the TRP among all gNBs.
func (p placedTRP) key() string { return nodeKey(&p.node) + "/" + strconv.Itoa(p.trp.ID) }

// trpTable holds the TRP information of the gNBs, per AMF.
type trpTable struct {
	mu      sync.Mutex
	fetched map[string]time.Time
	byAmf   map[string][]placedTRP
}

func (t *trpTable) get(amfID string, maxAge time.Duration, now time.Time) ([]placedTRP, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.fetched[amfID]
	if !ok || now.Sub(at) > maxAge {
		return nil, false
	}
	return t.byAmf[amfID], true
}

func (t *trpTable) put(amfID string, trps []placedTRP, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fetched == nil {
		t.fetched, t.byAmf = map[string]time.Time{}, map[string][]placedTRP{}
	}
	t.fetched[amfID], t.byAmf[amfID] = now, trps
}

// uplinkState is the uplink part of the service.
type uplinkState struct {
	inbox         nonUeInbox
	trps          trpTable
	subscriptions sync.Map // AMF instance ID -> subscription ID
	measurementID atomic.Uint32
}

func (s *Service) nextUplinkMeasurementID() int {
	return int(s.uplink.measurementID.Add(1)%nrppa.MaxMeasurementID) + 1
}

// wantUplink decides whether to try the uplink methods: enabled, an AMF to
// talk to, Cell ID short of the requested accuracy, and no answer without
// delay asked.
func (s *Service) wantUplink(session *Session, input *models.InputData, cell gad.Estimate, cellErr error) bool {
	if s.amf == nil || !s.cfg.Positioning.Uplink.Enabled || session.AmfInstanceID == "" {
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

func uplinkUsage(method models.PositioningMethod, usage models.Usage) models.PositioningMethodAndUsage {
	return models.PositioningMethodAndUsage{Method: method, Mode: models.POSITIONINGMODE_CONVENTIONAL, Usage: usage}
}

// uplinkMethods are the methods tried, for the usage report of a failure.
func (s *Service) uplinkMethods() []models.PositioningMethod {
	methods := []models.PositioningMethod{models.POSITIONINGMETHOD_UL_TDOA}
	if s.cfg.Positioning.Uplink.AoA {
		methods = append(methods, models.POSITIONINGMETHOD_UL_AOA)
	}
	return methods
}

// locateUplink runs UL-TDOA (and UL-AoA when enabled). It returns the
// estimate and the method that gave it.
func (s *Service) locateUplink(session *Session) (gad.Estimate, models.PositioningMethod, error) {
	cfg := s.cfg.Positioning.Uplink
	ctx := session.Context()
	deadline := time.Now().Add(time.Duration(cfg.TimeoutSeconds) * time.Second)
	if d, ok := ctx.Deadline(); ok {
		limit := d.Add(-fallbackMargin)
		if s.cfg.Positioning.ECIDEnabled() {
			limit = limit.Add(-ecidReserve)
		}
		if limit.Before(deadline) {
			deadline = limit
		}
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	log := s.log.With("correlationId", session.CorrelationID)

	s.subscribeNonUe(ctx, session.AmfInstanceID)
	trps, err := s.knownTRPs(ctx, session.AmfInstanceID)
	if err != nil {
		return gad.Estimate{}, "", fmt.Errorf("TRP information: %w", err)
	}
	if len(trps) < cfg.MinTRPs && (!cfg.AoA || len(trps) == 0) {
		log.Info("uplink positioning skipped", "trpsWithPosition", len(trps), "minTrps", cfg.MinTRPs)
		return gad.Estimate{}, "", errUplinkNotTried
	}

	transfer := amf.Transfer{AmfInstanceID: session.AmfInstanceID, UeContextID: session.UeContextID(), CorrelationID: session.CorrelationID}
	info, err := s.positioningInformation(ctx, session, transfer)
	if err != nil {
		return gad.Estimate{}, "", err
	}
	if cfg.Activation != config.ActivationNone {
		if actErr := s.activateSRS(ctx, session, transfer); actErr != nil {
			return gad.Estimate{}, "", actErr
		}
		defer s.deactivateSRS(transfer)
	}
	var rounds [][]trpResult
	for round := range cfg.Samples {
		results, measErr := s.measureTRPs(ctx, session.AmfInstanceID, trps, info)
		if measErr != nil {
			if round == 0 {
				return gad.Estimate{}, "", measErr
			}
			log.Info("measurement round failed, using the rounds done", "rounds", round, "err", measErr)
			break
		}
		rounds = append(rounds, results)
	}
	obs, keys := s.observations(log, rounds)
	fit, tdoaErr := uplink.TDOAFit(obs, s.cfg.Positioning.EllipseConfidence)
	if tdoaErr == nil {
		s.logFit(log, obs, keys, fit, len(rounds))
		return fit.Estimate, models.POSITIONINGMETHOD_UL_TDOA, nil
	}
	if !cfg.AoA {
		return gad.Estimate{}, "", fmt.Errorf("UL-TDOA with %d UL-RTOA results: %w", countRTOA(obs), tdoaErr)
	}
	radius := 0.0
	for _, t := range trps {
		radius = math.Max(radius, t.cellRange)
	}
	est, err := uplink.AoA(obs, radius, s.cfg.Positioning.EllipseConfidence)
	if err != nil {
		return gad.Estimate{}, "", fmt.Errorf("UL-TDOA with %d and UL-AoA: %w", countRTOA(obs), err)
	}
	log.Info("UL-AoA estimate")
	return est, models.POSITIONINGMETHOD_UL_AOA, nil
}

func countRTOA(obs []uplink.Observation) int {
	n := 0
	for _, o := range obs {
		if o.RTOA != nil {
			n++
		}
	}
	return n
}

// subscribeNonUe subscribes once per AMF to non UE associated NRPPa. A
// failure is logged only: the AMF can still deliver to the callback in the
// LMF profile.
func (s *Service) subscribeNonUe(ctx context.Context, amfID string) {
	if _, done := s.uplink.subscriptions.Load(amfID); done {
		return
	}
	id, err := s.amf.SubscribeNonUeNrppa(ctx, amfID, s.cfg.ApiRoot()+nrf.N2NotifyPath)
	if err != nil {
		s.log.Warn("NonUeN2InfoSubscribe failed", "amf", amfID, "err", err)
		return
	}
	s.uplink.subscriptions.Store(amfID, id)
	s.log.Info("subscribed to non UE associated NRPPa", "amf", amfID, "subscriptionId", id)
}

// Unsubscribe ends the NonUeN2InfoSubscribe subscriptions, at shutdown.
func (s *Service) Unsubscribe(ctx context.Context) {
	s.uplink.subscriptions.Range(func(key, value any) bool {
		if err := s.amf.UnsubscribeNonUeNrppa(ctx, key.(string), value.(string)); err != nil {
			s.log.Warn("NonUeN2InfoUnSubscribe failed", "amf", key, "err", err)
		}
		s.uplink.subscriptions.Delete(key)
		return true
	})
}

// knownTRPs returns the TRPs with a known position, asking the gNBs of the
// AMF again when the stored answer is too old.
func (s *Service) knownTRPs(ctx context.Context, amfID string) ([]placedTRP, error) {
	maxAge := time.Duration(s.cfg.Positioning.Uplink.TRPRefreshSeconds) * time.Second
	if trps, ok := s.uplink.trps.get(amfID, maxAge, s.now()); ok {
		return trps, nil
	}
	ctx, cancel := context.WithTimeout(ctx, trpRequestTimeout)
	defer cancel()
	request := &nrppa.TRPInformationRequest{
		TransactionID: s.nextTransactionID(),
		Types:         []nrppa.TRPInformationType{nrppa.TRPInfoNRPCI, nrppa.TRPInfoNGRANCGI, nrppa.TRPInfoARFCN, nrppa.TRPInfoGeoCoord},
	}
	if s.cfg.Positioning.NTN.Enabled {
		// NR Multi-RTT gives the UE the DL-PRS as assistance data and needs
		// the time of SFN 0 to place each round trip on the orbit.
		request.Types = append(request.Types, nrppa.TRPInfoPRSConfig, nrppa.TRPInfoSFNInitTime)
	}
	pdu, err := request.Encode()
	if err != nil {
		return nil, err
	}
	inbox, done := s.uplink.inbox.wait(request.TransactionID)
	defer done()
	if err := s.amf.SendNonUeNrppa(ctx, amfID, nil, pdu); err != nil {
		return nil, err
	}
	var (
		trps    []placedTRP
		answers int
		quiet   <-chan time.Time
	)
	for {
		select {
		case <-ctx.Done():
			if answers == 0 {
				// Remembered as no TRPs, so the next requests do not wait
				// again before the refresh time (e.g. gNBs without NRPPa).
				s.uplink.trps.put(amfID, nil, s.now())
				return nil, fmt.Errorf("no TRP information answer: %w", context.Cause(ctx))
			}
		case <-quiet:
		case in := <-inbox:
			answers++
			trps = append(trps, s.placeTRPs(in)...)
			quiet = time.After(trpQuietPeriod)
			continue
		}
		break
	}
	s.log.Info("TRP information", "amf", amfID, "gnbs", answers, "trpsWithPosition", len(trps))
	s.uplink.trps.put(amfID, trps, s.now())
	return trps, nil
}

// placeTRPs reads a TRP information answer and keeps the TRPs whose
// position is known: given by the gNB, else the configured cell found by
// NR CGI, by PCI and ARFCN, or by a PCI only one cell has.
func (s *Service) placeTRPs(in Nrppa) []placedTRP {
	log := s.log.With("ranNode", nodeKey(in.RanNode))
	if in.RanNode == nil {
		log.Warn("TRP information without RAN node ID, ignored")
		return nil
	}
	pdu, err := nrppa.Decode(in.PDU)
	if err != nil {
		log.Warn("undecodable TRP information answer", "err", err)
		return nil
	}
	msg, err := nrppa.Parse(pdu)
	switch m := msg.(type) {
	case *nrppa.TRPInformationFailure:
		log.Info("TRP information failure", "cause", m.Cause)
		return nil
	case *nrppa.TRPInformationResponse:
		if err != nil {
			log.Warn("TRP information response not comprehended", "err", err)
			return nil
		}
		var out []placedTRP
		for _, t := range m.TRPs {
			p := placedTRP{node: *in.RanNode, trp: t}
			cell := s.cellOfTRP(t)
			switch {
			case t.Position != nil:
				alt := t.Position.Altitude
				p.lat, p.lon, p.alt = t.Position.Latitude, t.Position.Longitude, &alt
			case cell != nil:
				p.lat, p.lon = cell.Latitude, cell.Longitude
			default:
				log.Info("TRP without known position", "trpId", t.ID)
				continue
			}
			if cell != nil {
				p.cellRange, p.cellID, p.offsetNs = cell.Radius, cell.NrCellID, cell.RTOAOffsetNs
				if cell.AntennaAltitude != nil {
					p.alt = cell.AntennaAltitude
				}
			}
			out = append(out, p)
		}
		return out
	}
	log.Warn("unexpected answer to TRP information request", "type", fmt.Sprintf("%T", msg), "err", err)
	return nil
}

func (s *Service) cellOfTRP(t nrppa.TRP) *config.Cell {
	if t.CGI != nil {
		if c := s.cfg.Cell(t.CGI.PLMN.MCC(), t.CGI.PLMN.MNC(), t.CGI.NRCellHex()); c != nil {
			return c
		}
	}
	if t.PCI != nil && t.ARFCN != nil {
		if c := s.cfg.CellByPCI(*t.PCI, *t.ARFCN); c != nil {
			return c
		}
	}
	if t.PCI != nil {
		return s.cfg.CellByPCIOnly(*t.PCI)
	}
	return nil
}

// nodeKey names a RAN node in logs and maps.
func nodeKey(n *models.GlobalRanNodeId) string {
	if n == nil {
		return "unknown"
	}
	id := "?"
	switch {
	case n.GNbId != nil:
		id = fmt.Sprintf("gnb-%s/%d", strings.ToLower(n.GNbId.GNBValue), n.GNbId.BitLength)
	case n.NgeNbId != nil:
		id = "ngenb-" + *n.NgeNbId
	}
	return n.PlmnId.Mcc + n.PlmnId.Mnc + "-" + id
}

// positioningInformation asks the serving gNB for the UE's SRS
// configuration (TS 38.455 clause 8.2.6).
func (s *Service) positioningInformation(ctx context.Context, session *Session, transfer amf.Transfer) (*nrppa.PositioningInformationResponse, error) {
	request := &nrppa.PositioningInformationRequest{TransactionID: s.nextTransactionID()}
	msg, err := s.exchangeUE(ctx, session, transfer, request.TransactionID, request)
	if err != nil {
		return nil, fmt.Errorf("positioning information: %w", err)
	}
	switch m := msg.(type) {
	case *nrppa.PositioningInformationResponse:
		if len(m.SRSConfiguration) == 0 {
			return nil, errors.New("positioning information response without SRS configuration")
		}
		return m, nil
	case *nrppa.PositioningInformationFailure:
		return nil, fmt.Errorf("positioning information failure, cause %s", m.Cause)
	}
	return nil, fmt.Errorf("unexpected answer %T to positioning information request", msg)
}

// activateSRS runs the positioning activation (TS 38.455 clause 8.2.9).
func (s *Service) activateSRS(ctx context.Context, session *Session, transfer amf.Transfer) error {
	cfg := s.cfg.Positioning.Uplink
	request := &nrppa.PositioningActivationRequest{
		TransactionID: s.nextTransactionID(),
		SRS:           nrppa.SRSType{Aperiodic: cfg.Activation == config.ActivationAperiodic, ResourceSetID: cfg.SRSResourceSetID},
	}
	msg, err := s.exchangeUE(ctx, session, transfer, request.TransactionID, request)
	if err != nil {
		return fmt.Errorf("positioning activation: %w", err)
	}
	switch m := msg.(type) {
	case *nrppa.PositioningActivationResponse:
		return nil
	case *nrppa.PositioningActivationFailure:
		return fmt.Errorf("positioning activation failure, cause %s", m.Cause)
	}
	return fmt.Errorf("unexpected answer %T to positioning activation", msg)
}

// deactivateSRS sends a POSITIONING DEACTIVATION (TS 38.455 clause 8.2.10)
// without waiting: the procedure has no answer.
func (s *Service) deactivateSRS(transfer amf.Transfer) {
	cfg := s.cfg.Positioning.Uplink
	m := &nrppa.PositioningDeactivation{TransactionID: s.nextTransactionID(), ResourceSetID: cfg.SRSResourceSetID, ReleaseAll: cfg.Activation == config.ActivationAperiodic}
	pdu, err := m.Encode()
	if err != nil {
		s.log.Warn("encode positioning deactivation", "err", err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), errorIndicationTimeout)
		defer cancel()
		if err := s.amf.SendNrppa(ctx, transfer, pdu); err != nil && !errors.Is(err, amf.ErrAttemptingToReachUE) {
			s.log.Warn("send positioning deactivation", "err", err)
		}
	}()
}

// exchangeUE sends a UE associated request and waits for the answer with
// its transaction ID, applying TS 38.455 clause 10 to what else arrives.
func (s *Service) exchangeUE(ctx context.Context, session *Session, transfer amf.Transfer, transactionID int, request interface{ Encode() ([]byte, error) }) (any, error) {
	pdu, err := request.Encode()
	if err != nil {
		return nil, err
	}
	if err := s.amf.SendNrppa(ctx, transfer, pdu); err != nil && !errors.Is(err, amf.ErrAttemptingToReachUE) {
		return nil, err
	}
	log := s.log.With("correlationId", session.CorrelationID, "transactionId", transactionID)
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no answer: %w", context.Cause(ctx))
		case in := <-session.Nrppa():
			msg, done, err := s.answerUE(log, transfer, transactionID, in.PDU)
			if done {
				return msg, err
			}
		}
	}
}

// answerUE handles one uplink UE associated PDU. done is false for a PDU
// that does not answer the request.
func (s *Service) answerUE(log *slog.Logger, transfer amf.Transfer, transactionID int, raw []byte) (any, bool, error) {
	pdu, err := nrppa.Decode(raw)
	if err != nil {
		log.Warn("undecodable NRPPa PDU", "err", err)
		s.sendErrorIndication(transfer, &nrppa.ErrorIndication{Cause: &nrppa.Cause{Group: nrppa.CauseProtocol, Value: nrppa.CauseProtoTransferSyntaxError}})
		return nil, false, nil
	}
	msg, notify, err := nrppa.ParseWithDiagnostics(pdu)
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
	if pdu.TransactionID != transactionID {
		log.Debug("NRPPa PDU of another transaction ignored", "pduTransactionId", pdu.TransactionID)
		return nil, false, nil
	}
	if m, ok := msg.(*nrppa.ErrorIndication); ok {
		cause := "none"
		if m.Cause != nil {
			cause = m.Cause.String()
		}
		return nil, true, fmt.Errorf("gNB sent error indication, cause %s", cause)
	}
	if err != nil {
		return nil, true, fmt.Errorf("answer not comprehended: %w", err)
	}
	if len(notify) > 0 {
		s.sendErrorIndication(transfer, &nrppa.ErrorIndication{
			TransactionID: pdu.TransactionID,
			Cause:         &nrppa.Cause{Group: nrppa.CauseProtocol, Value: nrppa.CauseProtoAbstractSyntaxErrorIgnore},
			Diagnostics:   nrppa.DiagnosticsFor(pdu, notify),
		})
	}
	return msg, true, nil
}

// trpResult is a measured TRP with its position.
type trpResult struct {
	trp  placedTRP
	meas nrppa.TRPMeasurement
}

// measureTRPs runs the measurement procedure (TS 38.455 clause 8.5.1) with
// every gNB that has TRPs of known position, in parallel, and returns the
// results of the gNBs that answered.
func (s *Service) measureTRPs(ctx context.Context, amfID string, trps []placedTRP, info *nrppa.PositioningInformationResponse) ([]trpResult, error) {
	cfg := s.cfg.Positioning.Uplink
	granularity := cfg.Granularity
	quantities := []nrppa.TRPMeasurementQuantity{
		{Type: nrppa.MeasULRTOA, Granularity: &granularity},
		{Type: nrppa.MeasULSRSRSRP},
	}
	if cfg.AoA {
		quantities = append(quantities, nrppa.TRPMeasurementQuantity{Type: nrppa.MeasULAoA})
	}
	byNode := map[string][]placedTRP{}
	var order []string
	for _, t := range trps {
		key := nodeKey(&t.node)
		if _, seen := byNode[key]; !seen {
			order = append(order, key)
		}
		if len(byNode[key]) < 64 {
			byNode[key] = append(byNode[key], t)
		}
	}
	type answer struct {
		results []trpResult
		err     error
	}
	answers := make(chan answer, len(order))
	for _, key := range order {
		node := byNode[key]
		go func() {
			r, err := s.measureNode(ctx, amfID, node, quantities, info)
			if err != nil {
				err = fmt.Errorf("%s: %w", key, err)
			}
			answers <- answer{r, err}
		}()
	}
	var (
		results []trpResult
		errs    []error
	)
	for range order {
		a := <-answers
		results = append(results, a.results...)
		if a.err != nil {
			errs = append(errs, a.err)
		}
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("no TRP measured: %w", errors.Join(errs...))
	}
	for _, err := range errs {
		s.log.Info("TRP measurement failed", "err", err)
	}
	return results, nil
}

func (s *Service) measureNode(ctx context.Context, amfID string, trps []placedTRP, quantities []nrppa.TRPMeasurementQuantity, info *nrppa.PositioningInformationResponse) ([]trpResult, error) {
	request := &nrppa.MeasurementRequest{
		TransactionID: s.nextTransactionID(), LMFMeasurementID: s.nextUplinkMeasurementID(), Quantities: quantities,
		SRSConfiguration: info.SRSConfiguration, SFNInitialisation: info.SFNInitialisation,
	}
	byID := map[int]placedTRP{}
	for _, t := range trps {
		request.TRPs = append(request.TRPs, t.trp.ID)
		byID[t.trp.ID] = t
	}
	pdu, err := request.Encode()
	if err != nil {
		return nil, err
	}
	inbox, done := s.uplink.inbox.wait(request.TransactionID)
	defer done()
	if err := s.amf.SendNonUeNrppa(ctx, amfID, []models.GlobalRanNodeId{trps[0].node}, pdu); err != nil {
		return nil, err
	}
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no measurement answer: %w", context.Cause(ctx))
		case in := <-inbox:
			p, err := nrppa.Decode(in.PDU)
			if err != nil {
				continue
			}
			msg, err := nrppa.Parse(p)
			switch m := msg.(type) {
			case *nrppa.MeasurementFailure:
				return nil, fmt.Errorf("measurement failure, cause %s", m.Cause)
			case *nrppa.ErrorIndication:
				return nil, errors.New("gNB sent error indication")
			case *nrppa.MeasurementResponse:
				if err != nil {
					return nil, fmt.Errorf("measurement response not comprehended: %w", err)
				}
				var out []trpResult
				for _, meas := range m.TRPs {
					if t, ok := byID[meas.TRPID]; ok {
						out = append(out, trpResult{trp: t, meas: meas})
					}
				}
				return out, nil
			}
		}
	}
}

// trpObservation is one TRP's solver input with what the logs show.
type trpObservation struct {
	trp   placedTRP
	rawNs float64 // centred UL-RTOA before calibration, NaN without RTOA
}

// observations turns the measurement rounds into solver input: UL-RTOA
// corrected by the TRP calibration and combined over the rounds, the
// circular mean of the angles of arrival, and the antenna height above the
// UE when both altitudes are known.
func (s *Service) observations(log *slog.Logger, rounds [][]trpResult) ([]uplink.Observation, []trpObservation) {
	cfg := s.cfg.Positioning.Uplink
	type acc struct {
		trp          placedTRP
		sigma        float64
		sin, cos     float64
		bearings     int
		angleSigma   float64
		measurements int
	}
	byKey := map[string]*acc{}
	var order []string
	calibrated := make([]map[string]float64, 0, len(rounds))
	raw := make([]map[string]float64, 0, len(rounds))
	for k, round := range rounds {
		cal, unc := map[string]float64{}, map[string]float64{}
		for _, r := range round {
			key := r.trp.key()
			a := byKey[key]
			if a == nil {
				a = &acc{trp: r.trp, sigma: cfg.TimingSigma, angleSigma: cfg.AngleSigma}
				byKey[key] = a
				order = append(order, key)
			}
			a.measurements++
			for _, res := range r.meas.Results {
				switch {
				case res.Type == nrppa.MeasULRTOA && res.RTOA != nil:
					t, ok := uplink.RTOASeconds(res.RTOA.K, res.RTOA.Value)
					if !ok {
						continue
					}
					unc[key] = t
					cal[key] = t - r.trp.offsetNs*1e-9
					if res.Quality != nil && res.Quality.Timing && res.Quality.Uncertainty() > 0 {
						a.sigma = res.Quality.Uncertainty()
					}
					log.Debug("UL-RTOA", "round", k, "trp", key, "nrCellId", r.trp.cellID, "rtoaNs", t*1e9, "sfn", res.SFN, "slot", res.Slot)
				case res.Type == nrppa.MeasULAoA && res.AoA != nil:
					var alpha *int
					if res.AoA.LCS != nil {
						alpha = &res.AoA.LCS.Alpha
					}
					b := uplink.Bearing(res.AoA.Azimuth, alpha) * math.Pi / 180
					a.sin += math.Sin(b)
					a.cos += math.Cos(b)
					a.bearings++
					if res.Quality != nil && !res.Quality.Timing && res.Quality.Uncertainty() > 0 {
						a.angleSigma = res.Quality.Uncertainty()
					}
				}
			}
		}
		calibrated = append(calibrated, cal)
		raw = append(raw, unc)
	}
	rtoa, n := uplink.CombineRounds(calibrated)
	rawCombined, _ := uplink.CombineRounds(raw)
	var (
		out  []uplink.Observation
		keys []trpObservation
	)
	for _, key := range order {
		a := byKey[key]
		o := uplink.Observation{Latitude: a.trp.lat, Longitude: a.trp.lon, AngleSigma: a.angleSigma}
		if v, ok := rtoa[key]; ok {
			o.RTOA = &v
			o.TimingSigma = a.sigma / math.Sqrt(float64(n))
		}
		if a.bearings > 0 {
			b := math.Mod(math.Atan2(a.sin, a.cos)*180/math.Pi+360, 360)
			o.Bearing = &b
		}
		if a.trp.alt != nil && cfg.UEAltitude != nil {
			o.Height = *a.trp.alt - *cfg.UEAltitude
		}
		if o.RTOA == nil && o.Bearing == nil {
			log.Info("TRP gave no usable result", "trp", key, "measurements", a.measurements)
			continue
		}
		rawNs := math.NaN()
		if v, ok := rawCombined[key]; ok {
			rawNs = v * 1e9
		}
		out = append(out, o)
		keys = append(keys, trpObservation{trp: a.trp, rawNs: rawNs})
	}
	return out, keys
}

// logFit logs a UL-TDOA solution with every TRP's values: enough to judge
// the fit and to calibrate the TRPs (tools/rtoa-calibrate.py reads these
// lines).
func (s *Service) logFit(log *slog.Logger, obs []uplink.Observation, keys []trpObservation, fit uplink.Fit, rounds int) {
	for i, o := range obs {
		if o.RTOA == nil {
			continue
		}
		t := keys[i].trp
		alt := math.NaN()
		if t.alt != nil {
			alt = *t.alt
		}
		log.Info("UL-TDOA TRP", "trp", t.key(), "nrCellId", t.cellID, "lat", t.lat, "lon", t.lon, "alt", alt,
			"rawNs", keys[i].rawNs, "offsetNs", t.offsetNs, "sigmaM", o.TimingSigma,
			"residualM", fit.Residuals[i], "dropped", slices.Contains(fit.Dropped, i))
	}
	log.Info("UL-TDOA estimate", "trps", countRTOA(obs), "dropped", len(fit.Dropped), "rounds", rounds,
		"rms", fit.RMS, "sigmaM", fit.Sigma, "lat", fit.Estimate.Latitude, "lon", fit.Estimate.Longitude)
}
