// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package uplink computes a UE position from gNB measurements of the UE's
// SRS: UL-TDOA from UL-RTOA (TS 38.305 clause 8.13) and UL-AoA from angles
// of arrival (clause 8.14).
package uplink

import (
	"errors"
	"math"

	"github.com/Shiva-Marshall/tossi-lmf/internal/gad"
)

// Physical constants.
const (
	speedOfLight = 299792458.0
	// Tc is the NR basic time unit 1/(480000 * 4096) s (TS 38.211 clause
	// 4.1).
	Tc          = 1.0 / (480000 * 4096)
	earthRadius = 6371000.0
)

// rtoaHalfRange is the UL-RTOA reporting range +-985024 Tc (TS 38.133 UL
// RTOA report mapping).
const rtoaHalfRange = 985024

// RTOASeconds converts an UL-RTOA report value with reporting step 2^k Tc
// to seconds, at the centre of the reported interval. Values at either end
// of the range only say the time is out of range: ok is false for them.
func RTOASeconds(k, value int) (seconds float64, ok bool) {
	if k < 0 || k > 5 {
		return 0, false
	}
	step := 1 << k
	top := (2*rtoaHalfRange)>>k + 1
	if value <= 0 || value >= top {
		return 0, false
	}
	// Values from the zero crossing up map from v + 985023, below it from
	// v + 985024.
	low := (value-1)*step - rtoaHalfRange
	if low >= 0 {
		low++
	}
	return (float64(low) + float64(step-1)/2) * Tc, true
}

// Bearing converts an UL-AoA azimuth report (0.1 degree steps, counter
// clockwise from geographic north in the global coordinate system, TS
// 38.215) to a bearing in degrees clockwise from north. alpha, when not
// nil, is the LCS to GCS bearing angle in 0.1 degree steps (TS 38.455
// clause 9.2.69), applied as a rotation about the vertical axis; downtilt
// and slant (beta, gamma) are not used.
func Bearing(azimuth int, alpha *int) float64 {
	ccw := float64(azimuth) / 10
	if alpha != nil {
		ccw += float64(*alpha) / 10
	}
	return math.Mod(720-ccw, 360)
}

// Observation is what one TRP measured.
type Observation struct {
	Latitude, Longitude float64 // TRP antenna, degrees
	// RTOA is the relative time of arrival in seconds, or nil.
	RTOA *float64
	// TimingSigma is the standard deviation of RTOA as a distance in
	// metres.
	TimingSigma float64
	// Bearing is the angle of arrival in degrees clockwise from north, or
	// nil.
	Bearing *float64
	// AngleSigma is the standard deviation of Bearing in degrees.
	AngleSigma float64
}

// Errors.
var (
	ErrTooFew        = errors.New("uplink: not enough measurements")
	ErrGeometry      = errors.New("uplink: TRP geometry does not fix a position")
	ErrNoConvergence = errors.New("uplink: no solution")
)

// Limits of a usable solution.
const (
	maxIterations  = 30
	stepTolerance  = 1e-3 // metres
	maxDistance    = 20000.0
	minUncertainty = 1.0
)

// plane is a local tangent plane: x east, y north, in metres.
type plane struct{ lat0, lon0, k float64 }

func newPlane(obs []Observation) plane {
	var lat, lon float64
	for _, o := range obs {
		lat += o.Latitude
		lon += o.Longitude
	}
	n := float64(len(obs))
	p := plane{lat0: lat / n, lon0: lon / n}
	p.k = math.Cos(p.lat0 * math.Pi / 180)
	return p
}

func (p plane) xy(lat, lon float64) (float64, float64) {
	return (lon - p.lon0) * math.Pi / 180 * earthRadius * p.k, (lat - p.lat0) * math.Pi / 180 * earthRadius
}

func (p plane) latLon(x, y float64) (float64, float64) {
	return p.lat0 + y/earthRadius*180/math.Pi, p.lon0 + x/(earthRadius*p.k)*180/math.Pi
}

// radiusFor is the radius of the circle holding the 2D Gaussian with
// largest standard deviation sigma with the given confidence.
func radiusFor(sigma float64, confidence int32) float64 {
	c := float64(confidence) / 100
	if c <= 0 || c >= 1 {
		c = 0.68
	}
	return math.Max(sigma*math.Sqrt(-2*math.Log(1-c)), minUncertainty)
}

// sym2 is a symmetric 2x2 matrix.
type sym2 struct{ a, b, d float64 }

func (m sym2) maxEigen() float64 {
	t, det := m.a+m.d, m.a*m.d-m.b*m.b
	return t/2 + math.Sqrt(math.Max(t*t/4-det, 0))
}

// TDOA solves the UE position from three or more UL-RTOA measurements: the
// arrival times differ by the distances to the TRPs, with the UE
// transmission time unknown. It is a weighted Gauss-Newton fit of the
// position and the common time offset in a local plane (2D), started from
// the TRP centroid and from each TRP. The uncertainty circle comes from the
// covariance of the fit at the given confidence.
func TDOA(obs []Observation, confidence int32) (gad.Estimate, error) {
	var use []Observation
	for _, o := range obs {
		if o.RTOA != nil {
			use = append(use, o)
		}
	}
	if len(use) < 3 {
		return gad.Estimate{}, ErrTooFew
	}
	p := newPlane(use)
	n := len(use)
	xs, ys, rs, ws := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i, o := range use {
		xs[i], ys[i] = p.xy(o.Latitude, o.Longitude)
		rs[i] = *o.RTOA * speedOfLight
		s := math.Max(o.TimingSigma, 0.1)
		ws[i] = 1 / (s * s)
	}
	type fit struct {
		x, y, cost float64
		cov        sym2
	}
	solve := func(x, y float64) (fit, bool) {
		var b float64
		for i := range n {
			b += rs[i] - math.Hypot(x-xs[i], y-ys[i])
		}
		b /= float64(n)
		for range maxIterations {
			// Normal equations of the 3 unknowns x, y, b.
			var h [3][3]float64
			var g [3]float64
			for i := range n {
				d := math.Max(math.Hypot(x-xs[i], y-ys[i]), 1e-6)
				j := [3]float64{(x - xs[i]) / d, (y - ys[i]) / d, 1}
				res := rs[i] - (d + b)
				for a := range 3 {
					g[a] += ws[i] * j[a] * res
					for c := range 3 {
						h[a][c] += ws[i] * j[a] * j[c]
					}
				}
			}
			inv, ok := invert3(h)
			if !ok {
				return fit{}, false
			}
			var step [3]float64
			for a := range 3 {
				for c := range 3 {
					step[a] += inv[a][c] * g[c]
				}
			}
			x, y, b = x+step[0], y+step[1], b+step[2]
			if math.Hypot(step[0], step[1]) < stepTolerance {
				var cost float64
				for i := range n {
					res := rs[i] - (math.Hypot(x-xs[i], y-ys[i]) + b)
					cost += ws[i] * res * res
				}
				return fit{x: x, y: y, cost: cost, cov: sym2{inv[0][0], inv[0][1], inv[1][1]}}, true
			}
		}
		return fit{}, false
	}
	var best *fit
	starts := [][2]float64{{0, 0}}
	for i := range n {
		starts = append(starts, [2]float64{xs[i] / 2, ys[i] / 2})
	}
	for _, s := range starts {
		f, ok := solve(s[0], s[1])
		if !ok || math.Hypot(f.x, f.y) > maxDistance {
			continue
		}
		// With exactly three TRPs both branches of the hyperbolas fit; keep
		// the solution nearer the TRPs.
		if best == nil || f.cost < best.cost-1e-6 || (math.Abs(f.cost-best.cost) <= 1e-6 && math.Hypot(f.x, f.y) < math.Hypot(best.x, best.y)) {
			best = &f
		}
	}
	if best == nil {
		return gad.Estimate{}, ErrNoConvergence
	}
	lat, lon := p.latLon(best.x, best.y)
	sigma := math.Sqrt(best.cov.maxEigen())
	return gad.Estimate{Latitude: lat, Longitude: lon, Horizontal: radiusFor(sigma, confidence), Confidence: confidence}, nil
}

func invert3(m [3][3]float64) ([3][3]float64, bool) {
	det := m[0][0]*(m[1][1]*m[2][2]-m[1][2]*m[2][1]) -
		m[0][1]*(m[1][0]*m[2][2]-m[1][2]*m[2][0]) +
		m[0][2]*(m[1][0]*m[2][1]-m[1][1]*m[2][0])
	scale := math.Abs(m[0][0]*m[1][1]*m[2][2]) + 1e-300
	if math.Abs(det) < 1e-12*scale {
		return m, false
	}
	var inv [3][3]float64
	inv[0][0] = (m[1][1]*m[2][2] - m[1][2]*m[2][1]) / det
	inv[0][1] = (m[0][2]*m[2][1] - m[0][1]*m[2][2]) / det
	inv[0][2] = (m[0][1]*m[1][2] - m[0][2]*m[1][1]) / det
	inv[1][0] = (m[1][2]*m[2][0] - m[1][0]*m[2][2]) / det
	inv[1][1] = (m[0][0]*m[2][2] - m[0][2]*m[2][0]) / det
	inv[1][2] = (m[0][2]*m[1][0] - m[0][0]*m[1][2]) / det
	inv[2][0] = (m[1][0]*m[2][1] - m[1][1]*m[2][0]) / det
	inv[2][1] = (m[0][1]*m[2][0] - m[0][0]*m[2][1]) / det
	inv[2][2] = (m[0][0]*m[1][1] - m[0][1]*m[1][0]) / det
	return inv, true
}

// AoA solves the UE position from angles of arrival. With two or more
// bearings it is the weighted least squares crossing of the bearing lines;
// the crossing must lie in front of every TRP. With one bearing the answer
// is the sector of radius cellRadius around it, as wide as twice the
// bearing standard deviation each side (at least 5 degrees).
func AoA(obs []Observation, cellRadius float64, confidence int32) (gad.Estimate, error) {
	var use []Observation
	for _, o := range obs {
		if o.Bearing != nil {
			use = append(use, o)
		}
	}
	switch len(use) {
	case 0:
		return gad.Estimate{}, ErrTooFew
	case 1:
		o := use[0]
		half := math.Max(2*o.AngleSigma, 5)
		return gad.Estimate{
			Latitude: o.Latitude, Longitude: o.Longitude, Horizontal: cellRadius, Confidence: confidence,
			Arc: &gad.Arc{OuterRadius: cellRadius, OffsetAngle: math.Mod(*o.Bearing-half+360, 360), IncludedAngle: 2 * half},
		}, nil
	}
	p := newPlane(use)
	n := len(use)
	xs, ys, nx, ny, sig := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i, o := range use {
		xs[i], ys[i] = p.xy(o.Latitude, o.Longitude)
		th := *o.Bearing * math.Pi / 180
		// Direction (sin, cos) in x east, y north; the normal is (cos, -sin).
		nx[i], ny[i] = math.Cos(th), -math.Sin(th)
		sig[i] = math.Max(o.AngleSigma, 0.1) * math.Pi / 180
	}
	x, y := 0.0, 0.0
	var cov sym2
	for iter := range 3 {
		var a, b, d, g0, g1 float64
		for i := range n {
			dist := 1000.0
			if iter > 0 {
				dist = math.Max(math.Hypot(x-xs[i], y-ys[i]), 1)
			}
			w := 1 / (dist * sig[i] * dist * sig[i])
			c := nx[i]*xs[i] + ny[i]*ys[i]
			a += w * nx[i] * nx[i]
			b += w * nx[i] * ny[i]
			d += w * ny[i] * ny[i]
			g0 += w * nx[i] * c
			g1 += w * ny[i] * c
		}
		det := a*d - b*b
		if math.Abs(det) < 1e-12*(a*d+1e-300) {
			return gad.Estimate{}, ErrGeometry
		}
		x, y = (d*g0-b*g1)/det, (a*g1-b*g0)/det
		cov = sym2{d / det, -b / det, a / det}
	}
	for i, o := range use {
		th := *o.Bearing * math.Pi / 180
		if (x-xs[i])*math.Sin(th)+(y-ys[i])*math.Cos(th) <= 0 {
			return gad.Estimate{}, ErrGeometry
		}
	}
	if math.Hypot(x, y) > maxDistance {
		return gad.Estimate{}, ErrNoConvergence
	}
	lat, lon := p.latLon(x, y)
	return gad.Estimate{Latitude: lat, Longitude: lon, Horizontal: radiusFor(math.Sqrt(cov.maxEigen()), confidence), Confidence: confidence}, nil
}
