// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package config reads the LMF configuration file.
package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v4"
)

// Config is the whole configuration file.
type Config struct {
	// NfInstanceID is the NF instance ID (UUID). The AMF uses its 16 octets
	// as the NGAP Routing ID towards the NG-RAN (TS 38.413 clause 9.3.3.13),
	// so it must stay the same across restarts. Generated when empty.
	NfInstanceID string `yaml:"nfInstanceId"`
	// LmfID is the LMF identification of TS 29.572 (lmfInfo.lmfId).
	LmfID string `yaml:"lmfId"`
	// NrfURI is the apiRoot of the NRF.
	NrfURI string `yaml:"nrfUri"`
	// HeartbeatSeconds is proposed to the NRF in the profile.
	HeartbeatSeconds int32 `yaml:"heartbeatSeconds"`

	Sbi         Sbi              `yaml:"sbi"`
	PlmnList    []Plmn           `yaml:"plmnList"`
	Positioning Positioning      `yaml:"positioning"`
	Cells       []Cell           `yaml:"cells"`
	Logging     Logging          `yaml:"logging"`
	cellIndex   map[string]*Cell `yaml:"-"`
}

// Sbi is the service based interface of the LMF.
type Sbi struct {
	Scheme      string `yaml:"scheme"`      // http or https
	BindAddress string `yaml:"bindAddress"` // listen address
	Port        int    `yaml:"port"`
	// RegisterAddress is the IPv4 address or FQDN put in the NF profile.
	RegisterAddress string `yaml:"registerAddress"`
	TLS             TLS    `yaml:"tls"`
}

// TLS holds the key and certificate files for https, and the CA bundle the
// client uses to verify peers (TS 33.501 clause 13.1). Without ca the system
// roots are used.
type TLS struct {
	Key string `yaml:"key"`
	Pem string `yaml:"pem"`
	CA  string `yaml:"ca"`
}

// Plmn is a PLMN served by the LMF.
type Plmn struct {
	Mcc string `yaml:"mcc"`
	Mnc string `yaml:"mnc"`
}

// Positioning holds positioning parameters.
type Positioning struct {
	// EllipseConfidence is the confidence (percent) given with an
	// uncertainty ellipse built from a cell radius (TS 23.032 clause 6.2).
	EllipseConfidence int32 `yaml:"ellipseConfidence"`
	// MaxResponseSeconds bounds one DetermineLocation when the consumer gives
	// no maximum response time.
	MaxResponseSeconds int `yaml:"maxResponseSeconds"`
	// ECID configures NR E-CID positioning (TS 38.305 clause 8.9).
	ECID ECID `yaml:"ecid"`
	// Uplink configures UL-TDOA and UL-AoA (TS 38.305 clauses 8.13 and
	// 8.14).
	Uplink Uplink `yaml:"uplink"`
	// NTN configures NR Multi-RTT for network verification of UE location
	// in NTN (TS 38.305 clause 8.10.1).
	NTN NTN `yaml:"ntn"`
}

// NTN configures positioning of UEs served by satellites: round trips
// measured at the satellite's TRP over its pass, the UE half over LPP and
// the gNB half over NRPPa, solved with the satellite ephemeris from OAM.
type NTN struct {
	Enabled bool `yaml:"enabled"`
	// SatellitesFile is the OAM satellite information (TS 38.305 clause
	// 5.4): a YAML file with a list "satellites", read again whenever it
	// changes, since every new ephemeris epoch rewrites it.
	SatellitesFile string `yaml:"satellitesFile"`
	// Satellites configured inline, used when no file is given.
	Satellites []Satellite `yaml:"satellites"`
	// MinRounds and MinSpanSeconds are needed before a fix is tried: one
	// pass has to cover enough of the satellite's arc. Defaults 10 and 60.
	MinRounds      int `yaml:"minRounds"`
	MinSpanSeconds int `yaml:"minSpanSeconds"`
	// RoundIntervalMs paces the measurement rounds of a request. Default
	// 1000.
	RoundIntervalMs int `yaml:"roundIntervalMs"`
	// HistorySeconds is how long the rounds of a UE are kept, across
	// requests; the UE is assumed not to move meanwhile. Default 900.
	HistorySeconds int `yaml:"historySeconds"`
	// Granularity is the reporting step 2^k Tc (0..5) asked from the UE and
	// the gNB. Default 0.
	Granularity int `yaml:"granularity"`
	// RangeSigma is the standard deviation of a range in metres when no
	// timing quality is reported. Default 30.
	RangeSigma float64 `yaml:"rangeSigma"`
	// UEAltitude is the height of the UE above the ellipsoid. Default 0.
	UEAltitude float64 `yaml:"ueAltitude"`
	// LPPResponseSeconds is the response time given to the UE. Default 8.
	LPPResponseSeconds int `yaml:"lppResponseSeconds"`
}

// Satellite is the OAM information of one satellite: its ephemeris as a
// position and velocity in ECEF at an epoch (TS 38.331 positionVelocity-r17),
// the delays to remove from a round trip, and the cells it carries (the
// association of TRPs and satellites, TS 38.305 clause 5.4).
type Satellite struct {
	ID       int        `yaml:"id"`
	Epoch    time.Time  `yaml:"epoch"`
	Position [3]float64 `yaml:"position"` // m, ECEF
	Velocity [3]float64 `yaml:"velocity"` // m/s, ECEF
	// CommonDelayUs is the part of the round trip outside the service link
	// (the feeder link of a transparent payload), microseconds.
	CommonDelayUs float64 `yaml:"commonDelayUs"`
	// RTTCalibrationNs is a fixed round trip error of the TRP, nanoseconds.
	RTTCalibrationNs float64 `yaml:"rttCalibrationNs"`
	// RangeInstant is the instant a round trip's range belongs to.
	// "midpoint" (default): halfway between the DL subframe i the UE
	// measured and the UL subframe j it answered with, which is where the
	// mean of the two legs of a real link lies. "uplink": at subframe j,
	// for a channel emulator that applies the whole round trip to the
	// uplink (the OCUDU rfsim channel, for example).
	RangeInstant string `yaml:"rangeInstant"`
	// TimeOffsetUs is added to every round's time: a fixed offset between
	// the gNB's SFN timing and the ephemeris time, microseconds.
	TimeOffsetUs float64 `yaml:"timeOffsetUs"`
	// Cells are the NR cell identities (9 hex digits) the satellite serves.
	Cells []string `yaml:"cells"`
}

// Values of Satellite.RangeInstant.
const (
	RangeAtMidpoint = "midpoint"
	RangeAtUplink   = "uplink"
)

// Defaults of NTN positioning.
const (
	DefaultNTNMinRounds   = 10
	DefaultNTNMinSpan     = 60
	DefaultNTNInterval    = 1000
	DefaultNTNHistory     = 900
	DefaultNTNRangeSigma  = 30.0
	DefaultNTNLPPResponse = 8
)

func (n *NTN) complete() []error {
	var errs []error
	if n.MinRounds <= 0 {
		n.MinRounds = DefaultNTNMinRounds
	}
	if n.MinRounds < 3 {
		errs = append(errs, fmt.Errorf("positioning.ntn.minRounds %d is less than 3", n.MinRounds))
	}
	if n.MinSpanSeconds <= 0 {
		n.MinSpanSeconds = DefaultNTNMinSpan
	}
	if n.RoundIntervalMs <= 0 {
		n.RoundIntervalMs = DefaultNTNInterval
	}
	if n.HistorySeconds <= 0 {
		n.HistorySeconds = DefaultNTNHistory
	}
	if n.Granularity < 0 || n.Granularity > 5 {
		errs = append(errs, fmt.Errorf("positioning.ntn.granularity %d is not 0..5", n.Granularity))
	}
	if n.RangeSigma <= 0 {
		n.RangeSigma = DefaultNTNRangeSigma
	}
	if n.LPPResponseSeconds <= 0 || n.LPPResponseSeconds > 128 {
		n.LPPResponseSeconds = DefaultNTNLPPResponse
	}
	for _, s := range n.Satellites {
		errs = append(errs, s.Check()...)
	}
	return errs
}

// Check validates a satellite entry.
func (s Satellite) Check() []error {
	var errs []error
	if s.Epoch.IsZero() {
		errs = append(errs, fmt.Errorf("satellite %d: no epoch", s.ID))
	}
	if r := math.Sqrt(s.Position[0]*s.Position[0] + s.Position[1]*s.Position[1] + s.Position[2]*s.Position[2]); r < 6.4e6 {
		errs = append(errs, fmt.Errorf("satellite %d: position %.0f m from the Earth's centre is not in orbit", s.ID, r))
	}
	switch s.RangeInstant {
	case "", RangeAtMidpoint, RangeAtUplink:
	default:
		errs = append(errs, fmt.Errorf("satellite %d: rangeInstant %q is not %s or %s", s.ID, s.RangeInstant, RangeAtMidpoint, RangeAtUplink))
	}
	if len(s.Cells) == 0 {
		errs = append(errs, fmt.Errorf("satellite %d: no cells", s.ID))
	}
	for _, c := range s.Cells {
		if !nrCellIDPattern.MatchString(c) {
			errs = append(errs, fmt.Errorf("satellite %d: cell %q is not 9 hex digits", s.ID, c))
		}
	}
	return errs
}

// SatelliteList is the OAM satellite file.
type SatelliteList struct {
	Satellites []Satellite `yaml:"satellites"`
}

// LoadSatellites reads and checks a satellite file.
func LoadSatellites(path string) ([]Satellite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l SatelliteList
	if err := yaml.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var errs []error
	for _, s := range l.Satellites {
		errs = append(errs, s.Check()...)
	}
	return l.Satellites, errors.Join(errs...)
}

// Uplink configures positioning from gNB measurements of the UE's SRS.
type Uplink struct {
	// Enabled lets the LMF run the uplink procedures when Cell ID does not
	// meet the requested accuracy. Default false: it needs TRPs whose
	// positions are known and gNBs that measure SRS.
	Enabled bool `yaml:"enabled"`
	// MinTRPs is the number of TRPs with a known position needed before the
	// LMF tries uplink positioning. Default 3 (UL-TDOA in 2D). With fewer,
	// only UL-AoA can give a result.
	MinTRPs int `yaml:"minTrps"`
	// AoA also requests UL angles of arrival. Default false.
	AoA bool `yaml:"aoa"`
	// Granularity is the timing reporting granularity factor k (0..5)
	// asked for UL-RTOA: a step of 2^k Tc (0.5 ns at k = 0).
	Granularity int `yaml:"granularity"`
	// TimingSigma (metres) and AngleSigma (degrees) are the measurement
	// standard deviations used when a gNB reports no quality.
	TimingSigma float64 `yaml:"timingSigma"`
	AngleSigma  float64 `yaml:"angleSigma"`
	// Activation names the SRS the LMF activates before measuring:
	// "none" (periodic SRS, the default), "semipersistent" or "aperiodic"
	// (TS 38.455 clause 8.2.9).
	Activation       string `yaml:"activation"`
	SRSResourceSetID int    `yaml:"srsResourceSetId"`
	// TimeoutSeconds bounds the uplink procedures of one request, so a
	// fallback method still has time. Default 5.
	TimeoutSeconds int `yaml:"timeoutSeconds"`
	// TRPRefreshSeconds is how long TRP information from the gNBs is
	// reused. Default 600.
	TRPRefreshSeconds int `yaml:"trpRefreshSeconds"`
	// Samples is the number of measurement rounds per request (on demand
	// MEASUREMENT REQUESTs one after the other); their UL-RTOA values are
	// combined, which lowers the noise by the square root of the count.
	// Default 1, at most 20.
	Samples int `yaml:"samples"`
	// UEAltitude is the altitude assumed for the UE in metres above the
	// WGS 84 ellipsoid (e.g. ground level plus 1.5 m). With the cells'
	// antennaAltitude it makes UL-TDOA distances 3D. Optional.
	UEAltitude *float64 `yaml:"ueAltitude"`
}

// MaxSamples bounds positioning.uplink.samples.
const MaxSamples = 20

// SRS activation choices.
const (
	ActivationNone           = "none"
	ActivationSemiPersistent = "semipersistent"
	ActivationAperiodic      = "aperiodic"
)

// Defaults of the uplink methods.
const (
	DefaultMinTRPs           = 3
	DefaultTimingSigma       = 3.0
	DefaultAngleSigma        = 5.0
	DefaultUplinkTimeout     = 5
	DefaultTRPRefreshSeconds = 600
)

func (u *Uplink) complete() []error {
	var errs []error
	if u.MinTRPs <= 0 {
		u.MinTRPs = DefaultMinTRPs
	}
	if u.Granularity < 0 || u.Granularity > 5 {
		errs = append(errs, fmt.Errorf("positioning.uplink.granularity %d is not 0..5", u.Granularity))
	}
	if u.TimingSigma <= 0 {
		u.TimingSigma = DefaultTimingSigma
	}
	if u.AngleSigma <= 0 {
		u.AngleSigma = DefaultAngleSigma
	}
	switch u.Activation {
	case "":
		u.Activation = ActivationNone
	case ActivationNone, ActivationSemiPersistent, ActivationAperiodic:
	default:
		errs = append(errs, fmt.Errorf("positioning.uplink.activation %q is not none, semipersistent or aperiodic", u.Activation))
	}
	if u.SRSResourceSetID < 0 || u.SRSResourceSetID > 15 {
		errs = append(errs, fmt.Errorf("positioning.uplink.srsResourceSetId %d is not 0..15", u.SRSResourceSetID))
	}
	if u.TimeoutSeconds <= 0 {
		u.TimeoutSeconds = DefaultUplinkTimeout
	}
	if u.TRPRefreshSeconds <= 0 {
		u.TRPRefreshSeconds = DefaultTRPRefreshSeconds
	}
	switch {
	case u.Samples == 0:
		u.Samples = 1
	case u.Samples < 0 || u.Samples > MaxSamples:
		errs = append(errs, fmt.Errorf("positioning.uplink.samples %d is not 1..%d", u.Samples, MaxSamples))
	}
	return errs
}

// ECID configures NR E-CID positioning with gNB measurements over NRPPa.
type ECID struct {
	// Enabled lets the LMF ask the serving gNB for E-CID measurements when
	// Cell ID does not meet the requested accuracy. Default true.
	Enabled *bool `yaml:"enabled"`
	// Quantities are the MeasurementQuantitiesValue names to request (TS
	// 38.455 clause 9.2.6). The default asks only for root values, cell-ID
	// and rSRP, which every gNB release decodes.
	Quantities []string `yaml:"quantities"`
	// Path loss model used to turn an RSRP into a distance band:
	// PL(d) = PathLossAt1mDb + 10 * PathLossExponent * log10(d / 1 m), with a
	// log normal shadowing of ShadowingDb standard deviation.
	PathLossExponent float64 `yaml:"pathLossExponent"`
	PathLossAt1mDb   float64 `yaml:"pathLossAt1mDb"`
	ShadowingDb      float64 `yaml:"shadowingDb"`
}

// ECIDEnabled reports whether E-CID positioning may be used.
func (p Positioning) ECIDEnabled() bool { return p.ECID.Enabled == nil || *p.ECID.Enabled }

// Cell is the geographic description of one NR cell, used by Cell ID
// positioning (TS 38.305 clause 4.3.1).
type Cell struct {
	Plmn     Plmn   `yaml:"plmn"`
	NrCellID string `yaml:"nrCellId"` // 36 bit NR cell identity, 9 hex digits
	// Latitude and Longitude of the antenna in degrees, WGS 84.
	Latitude  float64 `yaml:"latitude"`
	Longitude float64 `yaml:"longitude"`
	// Altitude of the coverage area in metres above the WGS 84 ellipsoid
	// and its uncertainty in metres. Both optional; altitude is reported
	// only when both are given.
	Altitude            *float64 `yaml:"altitude"`
	AltitudeUncertainty *float64 `yaml:"altitudeUncertainty"`
	// Radius of the cell coverage in metres.
	Radius float64 `yaml:"radius"`
	// PCI and ARFCN identify the cell in measurement reports that carry no
	// CGI (TS 38.455 clause 9.2.37). Optional.
	PCI   *int `yaml:"pci"`
	ARFCN *int `yaml:"arfcn"`
	// SSBPowerDbm is the SS/PBCH block EPRE (ss-PBCH-BlockPower, TS 38.331)
	// for RSRP based ranging. Optional.
	SSBPowerDbm *float64 `yaml:"ssbPowerDbm"`
	// AntennaAltitude is the height of the cell's receive antenna (its
	// TRP) in metres above the WGS 84 ellipsoid. With
	// positioning.uplink.ueAltitude it makes UL-TDOA distances 3D.
	AntennaAltitude *float64 `yaml:"antennaAltitude"`
	// RTOAOffsetNs is the receive timing calibration of the TRP: cable,
	// radio and antenna delay in nanoseconds, subtracted from every UL-RTOA
	// it reports. Only differences between TRPs matter; measure it with a
	// UE at a known position (tools/rtoa-calibrate.py).
	RTOAOffsetNs float64 `yaml:"rtoaOffsetNs"`
}

// Logging selects the log level.
type Logging struct {
	Level string `yaml:"level"` // debug, info, warn, error
}

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// Defaults applied by Load.
const (
	DefaultHeartbeatSeconds   = 60
	DefaultPort               = 8000
	DefaultEllipseConfidence  = 68
	DefaultMaxResponseSeconds = 30
)

var (
	mccPattern      = regexp.MustCompile(`^[0-9]{3}$`)
	mncPattern      = regexp.MustCompile(`^[0-9]{2,3}$`)
	nrCellIDPattern = regexp.MustCompile(`^[A-Fa-f0-9]{9}$`)
)

// Load reads and checks a configuration file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return Parse(raw)
}

// Parse decodes and checks a configuration.
func Parse(raw []byte) (*Config, error) {
	var c Config
	if err := yaml.Load(raw, &c, yaml.WithKnownFields()); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := c.complete(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) complete() error {
	var errs []error
	if c.NfInstanceID == "" {
		c.NfInstanceID = uuid.NewString()
	} else if _, err := uuid.Parse(c.NfInstanceID); err != nil {
		errs = append(errs, fmt.Errorf("nfInstanceId %q is not a UUID", c.NfInstanceID))
	}
	if c.LmfID == "" {
		c.LmfID = c.NfInstanceID
	}
	if u, err := url.Parse(c.NrfURI); err != nil || (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS) || u.Host == "" {
		errs = append(errs, fmt.Errorf("nrfUri %q is not an http(s) URI", c.NrfURI))
	}
	if c.HeartbeatSeconds <= 0 {
		c.HeartbeatSeconds = DefaultHeartbeatSeconds
	}
	errs = append(errs, c.Sbi.complete()...)
	if len(c.PlmnList) == 0 {
		errs = append(errs, errors.New("plmnList is empty"))
	}
	for _, p := range c.PlmnList {
		if err := p.check(); err != nil {
			errs = append(errs, err)
		}
	}
	if c.Positioning.EllipseConfidence <= 0 || c.Positioning.EllipseConfidence > 100 {
		c.Positioning.EllipseConfidence = DefaultEllipseConfidence
	}
	if c.Positioning.MaxResponseSeconds <= 0 {
		c.Positioning.MaxResponseSeconds = DefaultMaxResponseSeconds
	}
	errs = append(errs, c.Positioning.ECID.complete()...)
	errs = append(errs, c.Positioning.Uplink.complete()...)
	errs = append(errs, c.Positioning.NTN.complete()...)
	c.cellIndex = make(map[string]*Cell, len(c.Cells))
	for i := range c.Cells {
		cell := &c.Cells[i]
		if err := cell.check(); err != nil {
			errs = append(errs, err)
			continue
		}
		key := CellKey(cell.Plmn.Mcc, cell.Plmn.Mnc, cell.NrCellID)
		if _, dup := c.cellIndex[key]; dup {
			errs = append(errs, fmt.Errorf("cell %s listed twice", key))
			continue
		}
		c.cellIndex[key] = cell
	}
	if c.Logging.Level == "" {
		c.Logging.Level = "info"
	}
	return errors.Join(errs...)
}

func (s *Sbi) complete() []error {
	var errs []error
	switch s.Scheme {
	case "":
		s.Scheme = schemeHTTP
	case schemeHTTP:
	case schemeHTTPS:
		if s.TLS.Key == "" || s.TLS.Pem == "" {
			errs = append(errs, errors.New("sbi.tls key and pem are needed for https"))
		}
	default:
		errs = append(errs, fmt.Errorf("sbi.scheme %q is not http or https", s.Scheme))
	}
	if s.BindAddress == "" {
		s.BindAddress = "0.0.0.0"
	}
	if s.Port == 0 {
		s.Port = DefaultPort
	}
	if s.Port < 1 || s.Port > 65535 {
		errs = append(errs, fmt.Errorf("sbi.port %d out of range", s.Port))
	}
	if s.RegisterAddress == "" {
		errs = append(errs, errors.New("sbi.registerAddress is empty"))
	}
	return errs
}

func (p Plmn) check() error {
	if !mccPattern.MatchString(p.Mcc) || !mncPattern.MatchString(p.Mnc) {
		return fmt.Errorf("PLMN %s-%s is not a valid MCC and MNC", p.Mcc, p.Mnc)
	}
	return nil
}

func (c *Cell) check() error {
	if err := c.Plmn.check(); err != nil {
		return fmt.Errorf("cell %s: %w", c.NrCellID, err)
	}
	if !nrCellIDPattern.MatchString(c.NrCellID) {
		return fmt.Errorf("cell %q: nrCellId must be 9 hex digits (36 bits)", c.NrCellID)
	}
	if c.Latitude < -90 || c.Latitude > 90 || c.Longitude < -180 || c.Longitude > 180 {
		return fmt.Errorf("cell %s: latitude/longitude out of range", c.NrCellID)
	}
	if c.Radius <= 0 {
		return fmt.Errorf("cell %s: radius must be positive", c.NrCellID)
	}
	if c.AltitudeUncertainty != nil && *c.AltitudeUncertainty < 0 {
		return fmt.Errorf("cell %s: altitudeUncertainty must not be negative", c.NrCellID)
	}
	return nil
}

// Defaults of the E-CID path loss model: an urban macro exponent and the
// free space loss at 1 m for 3.5 GHz.
const (
	DefaultPathLossExponent = 3.5
	DefaultPathLossAt1mDb   = 43.3
	DefaultShadowingDb      = 8
)

// DefaultECIDQuantities are requested when none are configured.
var DefaultECIDQuantities = []string{"cell-ID", "rSRP"}

// ECIDQuantityNames are the MeasurementQuantitiesValue names in enumeration
// order (TS 38.455 clause 9.2.6).
var ECIDQuantityNames = []string{
	"cell-ID", "angleOfArrival", "timingAdvanceType1", "timingAdvanceType2", "rSRP", "rSRQ",
	"sS-RSRP", "sS-RSRQ", "cSI-RSRP", "cSI-RSRQ", "angleOfArrivalNR", "timingAdvanceNR", "uE-Rx-Tx-Time-Diff",
}

func (e *ECID) complete() []error {
	var errs []error
	if len(e.Quantities) == 0 {
		e.Quantities = DefaultECIDQuantities
	}
	for _, q := range e.Quantities {
		if !slices.Contains(ECIDQuantityNames, q) {
			errs = append(errs, fmt.Errorf("positioning.ecid.quantities: unknown %q", q))
		}
	}
	if e.PathLossExponent <= 0 {
		e.PathLossExponent = DefaultPathLossExponent
	}
	if e.PathLossAt1mDb <= 0 {
		e.PathLossAt1mDb = DefaultPathLossAt1mDb
	}
	if e.ShadowingDb <= 0 {
		e.ShadowingDb = DefaultShadowingDb
	}
	return errs
}

// QuantityIndexes returns the configured quantities as enumeration indexes.
func (e ECID) QuantityIndexes() []int {
	out := make([]int, 0, len(e.Quantities))
	for _, q := range e.Quantities {
		out = append(out, slices.Index(ECIDQuantityNames, q))
	}
	return out
}

// CellByPCI returns the configured cell with this PCI and ARFCN, or nil.
func (c *Config) CellByPCI(pci, arfcn int) *Cell {
	for i := range c.Cells {
		cell := &c.Cells[i]
		if cell.PCI != nil && cell.ARFCN != nil && *cell.PCI == pci && *cell.ARFCN == arfcn {
			return cell
		}
	}
	return nil
}

// CellByPCIOnly returns the configured cell with this PCI when exactly one
// cell has it, or nil.
func (c *Config) CellByPCIOnly(pci int) *Cell {
	var found *Cell
	for i := range c.Cells {
		cell := &c.Cells[i]
		if cell.PCI != nil && *cell.PCI == pci {
			if found != nil {
				return nil
			}
			found = cell
		}
	}
	return found
}

// CellKey is the lookup key of a cell: MCC, MNC and NR cell identity.
func CellKey(mcc, mnc, nrCellID string) string {
	return mcc + "-" + mnc + "-" + strings.ToLower(nrCellID)
}

// Cell returns the configured cell, or nil.
func (c *Config) Cell(mcc, mnc, nrCellID string) *Cell {
	return c.cellIndex[CellKey(mcc, mnc, nrCellID)]
}

// ApiRoot is the apiRoot under which the LMF serves its APIs.
func (c *Config) ApiRoot() string {
	return c.Sbi.Scheme + "://" + net.JoinHostPort(c.Sbi.RegisterAddress, strconv.Itoa(c.Sbi.Port))
}

// ListenAddress is the address the SBI server binds to.
func (c *Config) ListenAddress() string {
	return net.JoinHostPort(c.Sbi.BindAddress, strconv.Itoa(c.Sbi.Port))
}

// MaxResponseTime bounds one location request.
func (c *Config) MaxResponseTime() time.Duration {
	return time.Duration(c.Positioning.MaxResponseSeconds) * time.Second
}
