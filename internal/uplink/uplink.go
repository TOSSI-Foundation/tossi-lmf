// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package uplink computes a UE position from gNB measurements of the UE's
// SRS: UL-TDOA from UL-RTOA (TS 38.305 clause 8.13) and UL-AoA from angles
// of arrival (clause 8.14).
package uplink

import (
	"errors"
	"math"
	"slices"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/gad"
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
	// Value v stands for the interval from (v-1) 2^k - 985024 Tc, one step
	// wide (TS 38.133 tables 13.1.1-1 to -6 and 13.2.1-1 to -6; at the zero
	// crossing only the open and closed ends change sides).
	low := (value-1)*step - rtoaHalfRange
	return (float64(low) + float64(step)/2) * Tc, true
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
	// Height is the TRP antenna height above the UE in metres, used in the
	// UL-TDOA distances; 0 solves in 2D.
	Height float64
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

// Fit is a UL-TDOA solution with what it is based on.
type Fit struct {
	Estimate gad.Estimate
	// Residuals are the range residuals in metres, by observation index;
	// NaN for an observation without RTOA or dropped as an outlier.
	Residuals []float64
	// Dropped are the indexes of observations rejected as outliers.
	Dropped []int
	// RMS is the root mean square of the residuals over their standard
	// deviations; near 1 when the sigmas are right.
	RMS float64
	// Sigma is the largest horizontal standard deviation in metres.
	Sigma float64
}

// Outlier rejection: with at least minForRejection TRPs, the TRP with the
// largest residual beyond outlierZ standard deviations is dropped and the
// fit redone, as long as minForRejection - 1 TRPs remain. A blocked line of
// sight (NLOS) makes one TRP's arrival late; this keeps it from pulling the
// fix.
const (
	minForRejection = 5
	outlierZ        = 3.0
)

// TDOA solves the UE position from three or more UL-RTOA measurements; see
// TDOAFit.
func TDOA(obs []Observation, confidence int32) (gad.Estimate, error) {
	f, err := TDOAFit(obs, confidence)
	return f.Estimate, err
}

// TDOAFit solves the UE position from three or more UL-RTOA measurements:
// the arrival times differ by the distances to the TRPs, with the UE
// transmission time unknown. It is a weighted Gauss-Newton fit of the
// horizontal position and the common time offset in a local plane, started
// from the TRP centroid and from each TRP. Distances include each TRP's
// Height above the UE, so they are 3D when heights are known. The
// uncertainty circle comes from the covariance of the fit at the given
// confidence. Outliers are rejected as described above.
func TDOAFit(obs []Observation, confidence int32) (Fit, error) {
	var active []int
	for i, o := range obs {
		if o.RTOA != nil {
			active = append(active, i)
		}
	}
	if len(active) < 3 {
		return Fit{}, ErrTooFew
	}
	var dropped []int
	for {
		f, err := solveTDOA(obs, active)
		if err != nil {
			return Fit{}, err
		}
		worst, worstZ := -1, 0.0
		var sum float64
		for _, i := range active {
			z := f.res[i] / sigmaOf(obs[i])
			sum += z * z
			if math.Abs(z) > worstZ {
				worst, worstZ = i, math.Abs(z)
			}
		}
		if len(active) >= minForRejection && worstZ > outlierZ {
			dropped = append(dropped, worst)
			active = slices.DeleteFunc(active, func(i int) bool { return i == worst })
			continue
		}
		residuals := make([]float64, len(obs))
		for i := range residuals {
			residuals[i] = math.NaN()
		}
		for _, i := range active {
			residuals[i] = f.res[i]
		}
		lat, lon := f.p.latLon(f.x, f.y)
		sigma := math.Sqrt(f.cov.maxEigen())
		return Fit{
			Estimate:  gad.Estimate{Latitude: lat, Longitude: lon, Horizontal: radiusFor(sigma, confidence), Confidence: confidence},
			Residuals: residuals, Dropped: dropped, RMS: math.Sqrt(sum / float64(len(active))), Sigma: sigma,
		}, nil
	}
}

func sigmaOf(o Observation) float64 { return math.Max(o.TimingSigma, 0.1) }

type tdoaSolution struct {
	p          plane
	x, y, cost float64
	cov        sym2
	res        map[int]float64
}

// solveTDOA fits the observations listed in idx.
func solveTDOA(obs []Observation, idx []int) (tdoaSolution, error) {
	use := make([]Observation, len(idx))
	for k, i := range idx {
		use[k] = obs[i]
	}
	p := newPlane(use)
	n := len(use)
	xs, ys, hs, rs, ws := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i, o := range use {
		xs[i], ys[i] = p.xy(o.Latitude, o.Longitude)
		hs[i] = o.Height
		rs[i] = *o.RTOA * speedOfLight
		s := sigmaOf(o)
		ws[i] = 1 / (s * s)
	}
	dist := func(x, y float64, i int) float64 {
		return math.Sqrt((x-xs[i])*(x-xs[i]) + (y-ys[i])*(y-ys[i]) + hs[i]*hs[i])
	}
	solve := func(x, y float64) (tdoaSolution, bool) {
		var b float64
		for i := range n {
			b += rs[i] - dist(x, y, i)
		}
		b /= float64(n)
		for range maxIterations {
			// Normal equations of the 3 unknowns x, y, b.
			var h [3][3]float64
			var g [3]float64
			for i := range n {
				d := math.Max(dist(x, y, i), 1e-6)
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
				return tdoaSolution{}, false
			}
			var step [3]float64
			for a := range 3 {
				for c := range 3 {
					step[a] += inv[a][c] * g[c]
				}
			}
			x, y, b = x+step[0], y+step[1], b+step[2]
			if math.Hypot(step[0], step[1]) < stepTolerance {
				sol := tdoaSolution{p: p, x: x, y: y, cov: sym2{inv[0][0], inv[0][1], inv[1][1]}, res: map[int]float64{}}
				for i := range n {
					res := rs[i] - (dist(x, y, i) + b)
					sol.cost += ws[i] * res * res
					sol.res[idx[i]] = res
				}
				return sol, true
			}
		}
		return tdoaSolution{}, false
	}
	var best *tdoaSolution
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
		return tdoaSolution{}, ErrNoConvergence
	}
	return *best, nil
}

// CombineRounds merges UL-RTOA rounds into one set. In every round the UE
// sends at its own unknown time, so a round's values share an offset: each
// round is centred on its mean over the TRPs measured in every round, and
// the centred values are averaged per TRP. TRPs missing from any round are
// left out. The result has the standard deviation of one round divided by
// the square root of the number of rounds.
func CombineRounds(rounds []map[string]float64) (map[string]float64, int) {
	if len(rounds) == 0 {
		return nil, 0
	}
	var common []string
	for key := range rounds[0] {
		inAll := true
		for _, r := range rounds[1:] {
			if _, ok := r[key]; !ok {
				inAll = false
				break
			}
		}
		if inAll {
			common = append(common, key)
		}
	}
	out := make(map[string]float64, len(common))
	if len(common) == 0 {
		return out, len(rounds)
	}
	for _, r := range rounds {
		var mean float64
		for _, key := range common {
			mean += r[key]
		}
		mean /= float64(len(common))
		for _, key := range common {
			out[key] += (r[key] - mean) / float64(len(rounds))
		}
	}
	return out, len(rounds)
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
