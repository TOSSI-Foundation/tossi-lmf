// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package location

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/amf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/lpp"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrppa"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/ntn"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/uplink"
)

// NR Multi-RTT for network verification of UE location in NTN (TS 38.305
// clauses 8.10.1 and 8.10.4): the UE measures its Rx-Tx time difference on
// the DL-PRS of the satellite's TRP and reports it over LPP with the Rel-18
// subframe offset; the gNB measures its Rx-Tx time difference on the UE's
// SRS and reports it over NRPPa. Their sum is the round trip at that
// instant. One satellite gives one range per round, so the rounds of a UE
// are kept across requests until they cover enough of the pass; the
// satellite position of each round comes from the OAM ephemeris.

// errNTNNotTried means the serving cell is not carried by a configured
// satellite.
var errNTNNotTried = errors.New("NTN positioning not started")

// sfnCycle is the time of 1024 radio frames.
const sfnCycle = 10.24

// seconds between 1900-01-01 and 1970-01-01 (Relative Time 1900, TS 38.455
// clause 9.2.38).
const epoch1900 = 2208988800

// ntnRound is one round trip.
type ntnRound struct {
	at        time.Time
	satellite ntn.Vec3
	satID     int
	rangeM    float64
	sigma     float64
	rttUs     float64
	ueUs      float64
	gnbUs     float64
	sfnDelta  int // gNB frame minus UE frame
}

// ueRounds are the rounds of one UE with one ephemeris.
type ueRounds struct {
	key    string
	rounds []ntnRound
}

// ntnState is the NTN part of the service.
type ntnState struct {
	mu         sync.Mutex
	satellites []config.Satellite
	fileStamp  string
	history    map[string]*ueRounds // by SUPI
	sequence   map[string]int       // next downlink LPP sequence number, by SUPI
	capable    map[string]bool      // NR Multi-RTT capability, by SUPI
	transNum   atomic.Uint32
}

func (s *Service) ntnInit() {
	n := &s.ntn
	n.history, n.sequence, n.capable = map[string]*ueRounds{}, map[string]int{}, map[string]bool{}
}

// satellites returns the OAM satellite information, reading the file again
// when it changed.
func (s *Service) satellites() []config.Satellite {
	cfg := s.cfg.Positioning.NTN
	n := &s.ntn
	n.mu.Lock()
	defer n.mu.Unlock()
	if cfg.SatellitesFile == "" {
		return cfg.Satellites
	}
	info, err := os.Stat(cfg.SatellitesFile)
	if err != nil {
		s.log.Warn("NTN satellite file", "err", err)
		return n.satellites
	}
	stamp := fmt.Sprintf("%d/%d", info.ModTime().UnixNano(), info.Size())
	if stamp == n.fileStamp {
		return n.satellites
	}
	sats, err := config.LoadSatellites(cfg.SatellitesFile)
	if err != nil {
		s.log.Warn("NTN satellite file not used", "file", cfg.SatellitesFile, "err", err)
		return n.satellites
	}
	n.satellites, n.fileStamp = sats, stamp
	for _, sat := range sats {
		s.log.Info("NTN satellite", "id", sat.ID, "epoch", sat.Epoch.UTC().Format(time.RFC3339Nano), "cells", sat.Cells)
	}
	return sats
}

// satelliteOf returns the satellite that serves an NR cell.
func (s *Service) satelliteOf(nrCellHex string) *config.Satellite {
	sats := s.satellites()
	for i := range sats {
		for _, c := range sats[i].Cells {
			if strings.EqualFold(c, nrCellHex) {
				return &sats[i]
			}
		}
	}
	return nil
}

// wantNTN decides whether to try NTN Multi-RTT: enabled, the serving cell
// carried by a configured satellite, an AMF to talk to, Cell ID short of the
// requested accuracy and no answer without delay asked.
func (s *Service) wantNTN(session *Session, input *models.InputData, cell gad.Estimate, cellErr error) bool {
	if s.amf == nil || !s.cfg.Positioning.NTN.Enabled || session.AmfInstanceID == "" || session.Supi == "" {
		return false
	}
	ncgi, ok := input.GetNcgiOk()
	if !ok || s.satelliteOf(ncgi.NrCellId) == nil {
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

func ntnUsage(usage models.Usage) models.PositioningMethodAndUsage {
	return models.PositioningMethodAndUsage{Method: models.POSITIONINGMETHOD_MULTI_RTT, Mode: models.POSITIONINGMODE_UE_ASSISTED, Usage: usage}
}

// locateNTN runs NR Multi-RTT on the satellite of the serving cell until the
// rounds of the UE give an unambiguous fix within the requested accuracy, or
// the response time runs out.
func (s *Service) locateNTN(session *Session, input *models.InputData) (gad.Estimate, error) {
	cfg := s.cfg.Positioning.NTN
	ncgi := input.GetNcgi()
	sat := s.satelliteOf(ncgi.NrCellId)
	if sat == nil {
		return gad.Estimate{}, errNTNNotTried
	}
	ctx := session.Context()
	if d, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, d.Add(-fallbackMargin))
		defer cancel()
	}
	log := s.log.With("correlationId", session.CorrelationID, "supi", session.Supi, "satellite", sat.ID)
	transfer := amf.Transfer{AmfInstanceID: session.AmfInstanceID, UeContextID: session.UeContextID(), CorrelationID: session.CorrelationID}
	orbit := ntn.Orbit{Epoch: sat.Epoch, Position: ntn.Vec3(sat.Position), Velocity: ntn.Vec3(sat.Velocity)}

	if err := s.ntnCapabilities(ctx, session, transfer, log); err != nil {
		return gad.Estimate{}, err
	}
	s.subscribeNonUe(ctx, session.AmfInstanceID)
	trps, err := s.knownTRPs(ctx, session.AmfInstanceID)
	if err != nil {
		return gad.Estimate{}, fmt.Errorf("TRP information: %w", err)
	}
	trp, ok := servingTRP(trps, ncgi.NrCellId)
	if !ok {
		return gad.Estimate{}, fmt.Errorf("no TRP information for cell %s", ncgi.NrCellId)
	}
	if adErr := s.ntnAssistance(ctx, session, transfer, trp, log); adErr != nil {
		log.Info("NTN assistance data not sent", "err", adErr)
	}
	info, err := s.positioningInformation(ctx, session, transfer)
	if err != nil {
		return gad.Estimate{}, err
	}
	sfn0, ok := sfnZero(trp.trp, info)
	if !ok {
		return gad.Estimate{}, errors.New("no SFN initialisation time from the gNB: round trips cannot be placed on the orbit")
	}

	key := fmt.Sprintf("%s/%d/%s", session.Supi, sat.ID, sat.Epoch.UTC().Format(time.RFC3339Nano))
	want := math.Inf(1)
	qos := input.GetLocationQoS()
	if h, ok := qos.GetHAccuracyOk(); ok {
		want = float64(*h)
	}
	interval := time.Duration(cfg.RoundIntervalMs) * time.Millisecond
	var lastErr error
	for {
		round, roundErr := s.ntnRound(ctx, session, transfer, trp, info, sfn0, orbit, sat, log)
		if roundErr != nil {
			if ctx.Err() != nil {
				break
			}
			lastErr = roundErr
			log.Info("NTN round failed", "err", roundErr)
		} else {
			s.addRound(key, round)
		}
		est, sol, solveErr := s.ntnSolve(key)
		if solveErr == nil && !sol.Ambiguous && est.Horizontal <= want {
			s.logNTNFix(log, sol, est)
			return est, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
			continue
		}
		break
	}
	est, sol, err := s.ntnSolve(key)
	switch {
	case err != nil:
		if lastErr != nil {
			err = fmt.Errorf("%w (last round: %v)", err, lastErr)
		}
		return gad.Estimate{}, err
	case sol.Ambiguous:
		s.logNTNFix(log, sol, est)
		return gad.Estimate{}, fmt.Errorf("NTN Multi-RTT fix ambiguous: %d other solutions fit the %d rounds over %s", len(sol.Alternatives), sol.Best.Ranges, sol.Best.Span.Round(time.Second))
	}
	s.logNTNFix(log, sol, est)
	return est, nil
}

// servingTRP is the TRP of the serving cell.
func servingTRP(trps []placedTRP, nrCellHex string) (placedTRP, bool) {
	for _, t := range trps {
		if t.trp.CGI != nil && strings.EqualFold(t.trp.CGI.NRCellHex(), nrCellHex) {
			return t, true
		}
	}
	for _, t := range trps {
		if strings.EqualFold(t.cellID, nrCellHex) {
			return t, true
		}
	}
	return placedTRP{}, false
}

// sfnZero is the time of SFN 0 in Unix seconds: from the TRP information,
// else the positioning information.
func sfnZero(t nrppa.TRP, info *nrppa.PositioningInformationResponse) (float64, bool) {
	var v uint64
	switch {
	case t.SFNInitialisationTime != nil:
		v = *t.SFNInitialisationTime
	case len(info.SFNInitialisation) == 8:
		v = binary.BigEndian.Uint64(info.SFNInitialisation)
	default:
		return 0, false
	}
	return float64(v>>32) + float64(v&0xffffffff)/(1<<32) - epoch1900, true
}

// clockSkew is how far the gNB's clock may run ahead of the LMF's.
const clockSkew = 1.0 // s

// frameTime is the time of (sfn, slot) in the last SFN cycle that ends it
// before now: a measurement is reported after it is made, so it is up to
// one cycle (10.24 s) old, less the clock skew allowed between the gNB and
// the LMF.
func frameTime(sfn0 float64, sfn, slot, scs int, now time.Time) time.Time {
	offset := float64(sfn)*0.01 + float64(slot)*1e-3*15/float64(scs)
	nowS := float64(now.UnixNano()) / 1e9
	cycles := math.Floor((nowS + clockSkew - sfn0 - offset) / sfnCycle)
	t := sfn0 + cycles*sfnCycle + offset
	return time.Unix(0, int64(t*1e9)).UTC()
}

// roundInstant is the time a round trip's range belongs to. The time stamp
// names DL subframe i, sent by the satellite at dl; the subframe offset
// counts on to UL subframe j, the one closest in time to it at the UE (TS
// 38.215 clause 5.1.46), which reaches the satellite offset ms later on the
// gNB's frame timing. The downlink leg is the range at i, the uplink leg
// the range at j, so half the round trip is the range halfway between them
// (to millimetres for a LEO pass). A channel emulator that puts the whole
// round trip on the uplink makes it the range at j.
func roundInstant(dl time.Time, subframeOffset int, sat *config.Satellite) time.Time {
	j := time.Duration(subframeOffset) * time.Millisecond
	if sat.RangeInstant != config.RangeAtUplink {
		j /= 2
	}
	return dl.Add(j).Add(time.Duration(sat.TimeOffsetUs * float64(time.Microsecond)))
}

// ntnCapabilities runs the LPP capability transfer once per UE (TS 37.355
// clause 5.1.1).
func (s *Service) ntnCapabilities(ctx context.Context, session *Session, transfer amf.Transfer, log *slog.Logger) error {
	s.ntn.mu.Lock()
	capable, known := s.ntn.capable[session.Supi]
	s.ntn.mu.Unlock()
	if known {
		if !capable {
			return errors.New("UE does not support NR Multi-RTT")
		}
		return nil
	}
	m, err := s.lppExchange(ctx, session, transfer, false, &lpp.RequestCapabilities{MultiRTT: true}, func(b any) bool {
		_, ok := b.(*lpp.ProvideCapabilities)
		return ok
	})
	if err != nil {
		return fmt.Errorf("LPP capabilities: %w", err)
	}
	c := m.Body.(*lpp.ProvideCapabilities)
	capable = c.MultiRTT || c.Partial
	s.ntn.mu.Lock()
	s.ntn.capable[session.Supi] = capable
	s.ntn.mu.Unlock()
	log.Info("LPP capabilities", "multiRtt", c.MultiRTT, "partial", c.Partial)
	if !capable {
		return errors.New("UE does not support NR Multi-RTT")
	}
	return nil
}

// ntnAssistance gives the UE the DL-PRS of the serving TRP (TS 37.355 clause
// 5.2.2, TS 38.305 clause 8.10.3.1.2.1.1).
func (s *Service) ntnAssistance(ctx context.Context, session *Session, transfer amf.Transfer, trp placedTRP, log *slog.Logger) error {
	ad, err := prsAssistance(trp.trp)
	if err != nil {
		return err
	}
	_, err = s.lppExchange(ctx, session, transfer, true, &lpp.ProvideAssistanceData{MultiRTT: ad}, nil)
	if err == nil {
		log.Info("LPP DL-PRS assistance data sent", "trpId", trp.trp.ID, "resourceSets", len(ad.Layers[0].TRPs[0].Sets))
	}
	return err
}

// prsAssistance turns the NRPPa PRS configuration of a TRP into LPP
// assistance data, the TRP as its own reference.
func prsAssistance(t nrppa.TRP) (*lpp.DLPRSAssistance, error) {
	if len(t.PRS) == 0 {
		return nil, errors.New("TRP has no PRS configuration")
	}
	first := t.PRS[0]
	layer := lpp.PRSFrequencyLayer{
		SCS: first.SubcarrierSpacing, Bandwidth: first.Bandwidth, StartPRB: first.StartPRB,
		PointA: first.PointA, CombSize: first.CombSize, ExtendedCP: first.ExtendedCP,
	}
	trp := lpp.PRSTRP{DLPRSID: 0, PCI: t.PCI, ARFCN: t.ARFCN}
	for _, set := range t.PRS {
		if len(trp.Sets) == 2 {
			break
		}
		ls := lpp.PRSSet{ID: set.ID, PeriodSlots: set.PeriodSlots(), SlotOffset: set.SlotOffset, Symbols: set.Symbols, Power: set.TransmitPower}
		// NRPPa counts the repetition factor from rf1 (no repetition), LPP
		// from n2.
		if set.Repetition > 0 {
			rep, gap := set.Repetition-1, set.TimeGap
			ls.Repetition, ls.TimeGap = &rep, &gap
		}
		for _, r := range set.Resources {
			ls.Resources = append(ls.Resources, lpp.PRSResourceInfo{ID: r.ID, SequenceID: r.SequenceID, REOffset: r.REOffset, SlotOffset: r.SlotOffset, SymbolOffset: r.SymbolOffset})
		}
		trp.Sets = append(trp.Sets, ls)
	}
	layer.TRPs = []lpp.PRSTRP{trp}
	return &lpp.DLPRSAssistance{ReferenceID: 0, Layers: []lpp.PRSFrequencyLayer{layer}}, nil
}

// ntnRound measures one round trip: the gNB Rx-Tx over NRPPa and the UE
// Rx-Tx over LPP at the same time.
func (s *Service) ntnRound(ctx context.Context, session *Session, transfer amf.Transfer, trp placedTRP, info *nrppa.PositioningInformationResponse, sfn0 float64, orbit ntn.Orbit, sat *config.Satellite, log *slog.Logger) (ntnRound, error) {
	cfg := s.cfg.Positioning.NTN
	k := cfg.Granularity
	type gnbAnswer struct {
		res nrppa.TRPResult
		err error
	}
	gnbCh := make(chan gnbAnswer, 1)
	go func() {
		results, err := s.measureNode(ctx, session.AmfInstanceID, []placedTRP{trp}, []nrppa.TRPMeasurementQuantity{{Type: nrppa.MeasGNBRxTxTimeDiff, Granularity: &k}}, info)
		if err != nil {
			gnbCh <- gnbAnswer{err: fmt.Errorf("gNB Rx-Tx: %w", err)}
			return
		}
		for _, r := range results {
			for _, m := range r.meas.Results {
				if m.Type == nrppa.MeasGNBRxTxTimeDiff && m.RTOA != nil {
					gnbCh <- gnbAnswer{res: m}
					return
				}
			}
		}
		gnbCh <- gnbAnswer{err: errors.New("gNB Rx-Tx: no result in the measurement response")}
	}()
	request := &lpp.RequestLocationInformation{
		Type: lpp.LocationMeasurementsRequired, ResponseTime: cfg.LPPResponseSeconds,
		MultiRTT: &lpp.MultiRTTRequest{MeasurementInfo: true, MaxPerTRP: 1, Granularity: &k, NTN: true},
	}
	m, lppErr := s.lppExchange(ctx, session, transfer, false, request, func(b any) bool {
		_, ok := b.(*lpp.ProvideLocationInformation)
		return ok
	})
	g := <-gnbCh
	if lppErr != nil {
		return ntnRound{}, fmt.Errorf("UE Rx-Tx: %w", lppErr)
	}
	if g.err != nil {
		return ntnRound{}, g.err
	}
	pli := m.Body.(*lpp.ProvideLocationInformation)
	switch {
	case pli.MultiRTTError != nil:
		return ntnRound{}, fmt.Errorf("UE Rx-Tx: %s", pli.MultiRTTError)
	case pli.LocationError != nil:
		return ntnRound{}, fmt.Errorf("UE Rx-Tx: location error cause %d", *pli.LocationError)
	case pli.MultiRTT == nil || len(pli.MultiRTT.Elements) == 0:
		return ntnRound{}, errors.New("UE Rx-Tx: no measurement")
	}
	e := pli.MultiRTT.Elements[0]
	ueRxTx, ok := e.RxTx.Seconds()
	if !ok {
		return ntnRound{}, fmt.Errorf("UE Rx-Tx report %d out of range", e.RxTx.Value)
	}
	if e.NTN == nil {
		return ntnRound{}, errors.New("UE Rx-Tx without the NTN subframe offset")
	}
	gnbRxTx, ok := uplink.RTOASeconds(g.res.RTOA.K, g.res.RTOA.Value)
	if !ok {
		return ntnRound{}, fmt.Errorf("gNB Rx-Tx report %d out of range", g.res.RTOA.Value)
	}
	// TS 38.215 clause 5.1.46: the UE's whole Rx-Tx is the subframe offset
	// plus the reported time difference.
	ue := float64(e.NTN.SubframeOffset)*1e-3 + ueRxTx
	rtt := ue + gnbRxTx
	at := roundInstant(frameTime(sfn0, e.TimeStamp.SFN, e.TimeStamp.Slot, e.TimeStamp.SCS, s.now()), e.NTN.SubframeOffset, sat)
	satPos, err := orbit.At(at)
	if err != nil {
		return ntnRound{}, err
	}
	service := rtt - sat.CommonDelayUs*1e-6 - sat.RTTCalibrationNs*1e-9
	r := ntnRound{
		at: at, satellite: satPos, satID: sat.ID,
		rangeM: ntn.SpeedOfLight * service / 2, sigma: math.Max(cfg.RangeSigma, e.Quality.Metres()),
		rttUs: rtt * 1e6, ueUs: ue * 1e6, gnbUs: gnbRxTx * 1e6,
		sfnDelta: (g.res.SFN - e.TimeStamp.SFN + 1024) % 1024,
	}
	if r.sfnDelta > 512 {
		r.sfnDelta -= 1024
	}
	log.Debug("NTN round", "time", at.Format("15:04:05.000000"), "sfn", e.TimeStamp.SFN, "slot", e.TimeStamp.Slot, "gnbSfnDelta", r.sfnDelta,
		"ueRxTxUs", fmt.Sprintf("%.3f", r.ueUs), "subframeOffset", e.NTN.SubframeOffset, "dlDrift01ppm", e.NTN.DLTimingDrift,
		"gnbRxTxUs", fmt.Sprintf("%.3f", r.gnbUs), "rttUs", fmt.Sprintf("%.3f", r.rttUs), "rangeM", fmt.Sprintf("%.1f", r.rangeM),
		"satellite", fmt.Sprintf("%.1f %.1f %.1f", satPos[0], satPos[1], satPos[2]))
	return r, nil
}

// addRound stores a round in the UE's history, dropping old rounds and the
// rounds of another ephemeris.
func (s *Service) addRound(key string, r ntnRound) {
	cfg := s.cfg.Positioning.NTN
	supi := key[:strings.IndexByte(key, '/')]
	s.ntn.mu.Lock()
	defer s.ntn.mu.Unlock()
	h := s.ntn.history[supi]
	if h == nil || h.key != key {
		h = &ueRounds{key: key}
		s.ntn.history[supi] = h
	}
	oldest := r.at.Add(-time.Duration(cfg.HistorySeconds) * time.Second)
	kept := h.rounds[:0]
	for _, x := range h.rounds {
		if x.at.After(oldest) && !x.at.Equal(r.at) {
			kept = append(kept, x)
		}
	}
	h.rounds = append(kept, r)
}

// ntnSolve solves the UE's rounds when they are enough.
func (s *Service) ntnSolve(key string) (gad.Estimate, ntn.Solution, error) {
	cfg := s.cfg.Positioning.NTN
	supi := key[:strings.IndexByte(key, '/')]
	s.ntn.mu.Lock()
	var ranges []ntn.Range
	if h := s.ntn.history[supi]; h != nil && h.key == key {
		for _, r := range h.rounds {
			ranges = append(ranges, ntn.Range{Time: r.at, Satellite: r.satellite, Metres: r.rangeM, Sigma: r.sigma, SatID: r.satID})
		}
	}
	s.ntn.mu.Unlock()
	if len(ranges) < cfg.MinRounds {
		return gad.Estimate{}, ntn.Solution{}, fmt.Errorf("%d NTN round trips, %d needed", len(ranges), cfg.MinRounds)
	}
	span := ranges[len(ranges)-1].Time.Sub(ranges[0].Time)
	if span < time.Duration(cfg.MinSpanSeconds)*time.Second {
		return gad.Estimate{}, ntn.Solution{}, fmt.Errorf("NTN round trips over %s, %ds needed", span.Round(time.Second), cfg.MinSpanSeconds)
	}
	sol, err := ntn.Solve(ranges, cfg.UEAltitude)
	if err != nil {
		return gad.Estimate{}, sol, err
	}
	confidence := s.cfg.Positioning.EllipseConfidence
	est := gad.Estimate{
		Latitude: sol.Best.Latitude, Longitude: sol.Best.Longitude,
		Horizontal: ntn.RadiusFor(sol.Best.SemiMajor, confidence), Confidence: confidence,
	}
	return est, sol, nil
}

func (s *Service) logNTNFix(log *slog.Logger, sol ntn.Solution, est gad.Estimate) {
	b := sol.Best
	args := []any{
		"lat", fmt.Sprintf("%.6f", b.Latitude), "lon", fmt.Sprintf("%.6f", b.Longitude),
		"semiMajorM", math.Round(b.SemiMajor), "semiMinorM", math.Round(b.SemiMinor), "orientationDeg", math.Round(b.Orientation),
		"radiusM", math.Round(est.Horizontal), "rangeRmsM", fmt.Sprintf("%.1f", b.RMS), "rounds", b.Ranges, "spanS", math.Round(b.Span.Seconds()),
		"ambiguous", sol.Ambiguous,
	}
	for i, a := range sol.Alternatives {
		args = append(args, fmt.Sprintf("alternative%d", i+1), fmt.Sprintf("%.6f,%.6f rms %.1f m", a.Latitude, a.Longitude, a.RMS))
	}
	log.Info("NTN Multi-RTT fix", args...)
}

// lppExchange sends an LPP message and, unless want is nil, waits for the
// UE's message of the same transaction that want accepts. Acknowledgements
// the UE asks for are sent (TS 37.355 clause 4.3.3) and repeated uplink
// messages of the session are dropped (clause 4.3.2). Only the request's
// goroutine reads the session's LPP.
func (s *Service) lppExchange(ctx context.Context, session *Session, transfer amf.Transfer, end bool, body any, want func(any) bool) (*lpp.Message, error) {
	number := int(s.ntn.transNum.Add(1) % 256)
	msg := &lpp.Message{
		Transaction:    &lpp.TransactionID{Initiator: lpp.InitiatorLocationServer, Number: number},
		EndTransaction: end, Body: body,
	}
	seq := s.nextLPPSequence(session.Supi)
	msg.SequenceNumber = &seq
	pdu, err := lpp.Encode(msg)
	if err != nil {
		return nil, err
	}
	log := s.log.With("correlationId", session.CorrelationID, "lppTransaction", number)
	log.Debug("LPP downlink", "body", lpp.Name(body), "sequence", seq, "bytes", len(pdu)) // never its contents: positioning data
	if err := s.amf.SendLpp(ctx, transfer, pdu); err != nil && !errors.Is(err, amf.ErrAttemptingToReachUE) {
		return nil, err
	}
	if want == nil {
		return nil, nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no LPP answer: %w", context.Cause(ctx))
		case raw := <-session.Lpp():
			m, err := lpp.Decode(raw)
			log.Debug("LPP uplink", "body", lppBodyName(m), "bytes", len(raw), "err", err)
			if m != nil && m.Ack != nil && m.Ack.Requested && m.SequenceNumber != nil {
				s.sendLPPAck(transfer, *m.SequenceNumber, log)
			}
			if m != nil && m.SequenceNumber != nil && repeatedUplink(session, *m.SequenceNumber) {
				log.Debug("repeated LPP uplink dropped", "sequence", *m.SequenceNumber)
				continue
			}
			if err != nil {
				log.Warn("LPP uplink not comprehended", "err", err)
				continue
			}
			switch b := m.Body.(type) {
			case nil:
				continue
			case *lpp.Abort:
				return nil, fmt.Errorf("UE aborted the LPP session, cause %v", derefInt(b.Cause))
			case *lpp.Error:
				return nil, fmt.Errorf("UE sent an LPP error, cause %v", derefInt(b.Cause))
			}
			if m.Transaction != nil && m.Transaction.Number == number && m.Transaction.Initiator == lpp.InitiatorLocationServer && want(m.Body) {
				return m, nil
			}
			log.Debug("LPP uplink of another transaction ignored", "body", lpp.Name(m.Body))
		}
	}
}

func lppBodyName(m *lpp.Message) string {
	if m == nil {
		return "undecodable"
	}
	return lpp.Name(m.Body)
}

func derefInt(p *int) any {
	if p == nil {
		return "absent"
	}
	return *p
}

func (s *Service) nextLPPSequence(supi string) int {
	s.ntn.mu.Lock()
	defer s.ntn.mu.Unlock()
	v := s.ntn.sequence[supi]
	s.ntn.sequence[supi] = (v + 1) % 256
	return v
}

// repeatedUplink reports a message with the sequence number of the UE's
// last one in the session (TS 37.355 clause 4.3.2). The UE numbers each LPP
// session from 0, so this is per session, not per UE.
func repeatedUplink(session *Session, seq int) bool {
	repeated := session.lastUplinkSequence == seq
	session.lastUplinkSequence = seq
	return repeated
}

// sendLPPAck acknowledges an uplink message (TS 37.355 clause 4.3.3)
// without waiting.
func (s *Service) sendLPPAck(transfer amf.Transfer, seq int, log *slog.Logger) {
	pdu, err := lpp.Encode(&lpp.Message{Ack: &lpp.Acknowledgement{Indicator: &seq}})
	if err != nil {
		log.Warn("encode LPP acknowledgement", "err", err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), errorIndicationTimeout)
		defer cancel()
		if err := s.amf.SendLpp(ctx, transfer, pdu); err != nil && !errors.Is(err, amf.ErrAttemptingToReachUE) {
			log.Warn("send LPP acknowledgement", "err", err)
		}
	}()
}
