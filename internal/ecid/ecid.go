// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package ecid turns the NR E-CID measurements a gNB reports over NRPPa
// (TS 38.305 clause 8.9, TS 38.455 clause 8.2) into a position estimate.
// TS 38.305 leaves the technique to the implementation; this one uses:
//
//   - the serving cell reported by the gNB, at the antenna position the gNB
//     gives or else the configured one;
//   - with RSRP from two or more cells of known position, the power weighted
//     centroid of their sites;
//   - with the serving cell RSRP and its SS/PBCH block power, a distance
//     band from a log distance path loss model, as an ellipsoid arc.
package ecid

import (
	"errors"
	"fmt"
	"math"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrppa"
)

// Technique names the way an estimate was built, for logs.
type Technique string

const (
	ServingCell      Technique = "serving-cell"
	WeightedCentroid Technique = "weighted-centroid"
	RSRPRanging      Technique = "rsrp-ranging"
)

const (
	earthRadius = 6371008.8 // mean radius, metres
	// minUncertainty keeps a centroid from claiming more than RSRP can tell.
	minUncertainty = 50.0
	// rangingConfidence is the share of a normal shadowing distribution
	// within one standard deviation.
	rangingConfidence = 68
)

// ErrUnknownCell is returned when the serving cell has no configured
// position and the gNB gave none.
var ErrUnknownCell = errors.New("ecid: serving cell position unknown")

// SSRSRPdBm maps an SS-RSRP or CSI-RSRP report value (TS 38.133 table
// 10.1.6.1-1, 1 dB steps from -156 dBm) to the middle of its range in dBm.
// It reports false for a value that carries no measurement.
func SSRSRPdBm(v int) (float64, bool) {
	switch {
	case v < 0 || v > 126:
		return 0, false
	case v == 0:
		return -156.5, true
	case v == 126:
		return -30.5, true
	}
	return -156.5 + float64(v), true
}

// EUTRARSRPdBm maps an E-UTRA RSRP report value (TS 36.133 table 9.1.4-1,
// 1 dB steps from -140 dBm) to the middle of its range.
func EUTRARSRPdBm(v int) (float64, bool) {
	switch {
	case v < 0 || v > 97:
		return 0, false
	case v == 0:
		return -140.5, true
	case v == 97:
		return -43.5, true
	}
	return -140.5 + float64(v), true
}

type site struct {
	lat, lon float64
	dBm      float64
	// ss marks an SS-RSRP: only that one compares with the SS/PBCH block
	// power, a CSI-RSRP depends on the CSI-RS power offset.
	ss   bool
	cell *config.Cell
}

// Estimate builds the position from an E-CID result.
func Estimate(c *config.Config, res *nrppa.ECIDResult) (gad.Estimate, Technique, error) {
	serving := res.ServingCell
	if serving.EUTRA {
		return gad.Estimate{}, "", fmt.Errorf("ecid: E-UTRA serving cell %07x not supported", serving.CellID)
	}
	cell := c.Cell(serving.PLMN.MCC(), serving.PLMN.MNC(), serving.NRCellHex())
	if cell == nil {
		return gad.Estimate{}, "", fmt.Errorf("%w: %s-%s-%s", ErrUnknownCell, serving.PLMN.MCC(), serving.PLMN.MNC(), serving.NRCellHex())
	}
	lat, lon := cell.Latitude, cell.Longitude
	if ap := res.AccessPoint; ap != nil {
		lat, lon = ap.Degrees()
	}
	e := gad.Estimate{Latitude: lat, Longitude: lon, Horizontal: cell.Radius, Confidence: c.Positioning.EllipseConfidence}
	if cell.Altitude != nil && cell.AltitudeUncertainty != nil {
		altitude := *cell.Altitude
		e.Altitude, e.Vertical = &altitude, *cell.AltitudeUncertainty
	}

	sites := measuredSites(c, res, cell, lat, lon)
	if len(sites) >= 2 {
		centroid(&e, sites, cell.Radius)
		return e, WeightedCentroid, nil
	}
	if len(sites) == 1 && sites[0].cell == cell && sites[0].ss && cell.SSBPowerDbm != nil {
		if rangeBand(&e, c.Positioning.ECID, *cell.SSBPowerDbm-sites[0].dBm, cell.Radius) {
			return e, RSRPRanging, nil
		}
	}
	return e, ServingCell, nil
}

// measuredSites collects the cells with a cell level RSRP whose position is
// known: per cell the strongest SS-RSRP, else the strongest CSI-RSRP.
func measuredSites(c *config.Config, res *nrppa.ECIDResult, serving *config.Cell, servLat, servLon float64) []site {
	best := map[*config.Cell]site{}
	for _, m := range res.Measured {
		ss := m.Quantity == nrppa.QuantitySSRSRP
		if !ss && m.Quantity != nrppa.QuantityCSIRSRP {
			continue // RSRQ and E-UTRA results are not used
		}
		for _, cm := range m.Cells {
			if cm.Value == nil {
				continue
			}
			dBm, ok := SSRSRPdBm(*cm.Value)
			if !ok {
				continue
			}
			var cell *config.Cell
			if cm.CGI != nil && !cm.CGI.EUTRA {
				cell = c.Cell(cm.CGI.PLMN.MCC(), cm.CGI.PLMN.MNC(), cm.CGI.NRCellHex())
			}
			if cell == nil {
				cell = c.CellByPCI(cm.PCI, cm.ARFCN)
			}
			if cell == nil {
				continue
			}
			s := site{lat: cell.Latitude, lon: cell.Longitude, dBm: dBm, ss: ss, cell: cell}
			if cell == serving {
				s.lat, s.lon = servLat, servLon
			}
			old, seen := best[cell]
			if !seen || (ss && !old.ss) || (ss == old.ss && dBm > old.dBm) {
				best[cell] = s
			}
		}
	}
	out := make([]site, 0, len(best))
	for _, s := range best {
		out = append(out, s)
	}
	return out
}

// centroid puts the estimate at the power weighted centroid of the sites,
// in a local tangent plane at the first site. The uncertainty is the
// weighted RMS distance of the sites from the centroid, kept between
// minUncertainty and the serving cell radius.
func centroid(e *gad.Estimate, sites []site, servingRadius float64) {
	lat0, lon0 := sites[0].lat, sites[0].lon
	k := math.Cos(lat0 * math.Pi / 180)
	toXY := func(lat, lon float64) (float64, float64) {
		return (lon - lon0) * math.Pi / 180 * earthRadius * k, (lat - lat0) * math.Pi / 180 * earthRadius
	}
	var sw, sx, sy float64
	weights := make([]float64, len(sites))
	for i, s := range sites {
		weights[i] = math.Pow(10, s.dBm/10)
		x, y := toXY(s.lat, s.lon)
		sw += weights[i]
		sx += weights[i] * x
		sy += weights[i] * y
	}
	cx, cy := sx/sw, sy/sw
	var spread float64
	for i, s := range sites {
		x, y := toXY(s.lat, s.lon)
		spread += weights[i] * ((x-cx)*(x-cx) + (y-cy)*(y-cy))
	}
	e.Latitude = lat0 + cy/earthRadius*180/math.Pi
	e.Longitude = lon0 + cx/(earthRadius*k)*180/math.Pi
	e.Horizontal = math.Min(math.Max(math.Sqrt(spread/sw), minUncertainty), servingRadius)
	e.Confidence = 0 // not known for this technique
	e.Arc = nil
}

// rangeBand turns the serving cell path loss into a distance band around
// the antenna. It reports false when the band lies outside the cell.
func rangeBand(e *gad.Estimate, m config.ECID, pathLoss, radius float64) bool {
	distance := func(pl float64) float64 { return math.Pow(10, (pl-m.PathLossAt1mDb)/(10*m.PathLossExponent)) }
	inner := distance(pathLoss - m.ShadowingDb)
	outer := math.Min(distance(pathLoss+m.ShadowingDb), radius)
	if inner >= outer {
		return false
	}
	e.Horizontal = outer
	e.Confidence = rangingConfidence
	e.Arc = &gad.Arc{InnerRadius: inner, OuterRadius: outer, IncludedAngle: 360}
	return true
}
