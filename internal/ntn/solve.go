// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package ntn

import (
	"errors"
	"math"
	"slices"
	"time"
)

// Range is one round trip turned into a distance: the service link range
// from the UE to the satellite at an instant.
type Range struct {
	Time      time.Time
	Satellite Vec3    // ECEF at Time
	Metres    float64 // c (RTT - common delay - calibration) / 2
	Sigma     float64 // standard deviation in metres, 0 for the default
	SatID     int
}

// Fix is a solution on the Earth's surface.
type Fix struct {
	Latitude, Longitude float64 // degrees
	Height              float64 // metres, as given to Solve
	RMS                 float64 // range residual RMS, metres
	// SemiMajor and SemiMinor are the 1-sigma horizontal ellipse in metres;
	// Orientation is the major axis in degrees clockwise from north.
	SemiMajor, SemiMinor, Orientation float64
	Ranges                            int
	Span                              time.Duration
	Iterations                        int
}

// Solution is the best fix and the other fixes that explain the ranges
// almost as well: two of them mean the side of the ground track is not yet
// known (a single pass fits its mirror image too).
type Solution struct {
	Best         Fix
	Alternatives []Fix
	Ambiguous    bool
}

var (
	// ErrTooFewRanges means fewer than three ranges.
	ErrTooFewRanges = errors.New("ntn: at least three ranges are needed")
	// ErrNoConvergence means no start converged.
	ErrNoConvergence = errors.New("ntn: no solution converged")
)

// Solver parameters.
const (
	defaultSigma   = 30.0   // m, when a range has none
	maxIterations  = 200    // damped Gauss-Newton steps per start
	stepTolerance  = 0.01   // m
	distinctFix    = 2000.0 // m: fixes closer than this are one
	ambiguityRatio = 3.0    // an alternative whose RMS is within this factor makes the fix ambiguous
	startOffset    = 1.0e6  // m: cross-track starts either side of the closest approach
)

// Solve finds the UE on the ellipsoid surface at height h from the ranges,
// starting from the sub-satellite point of the closest approach and from
// points either side of the ground track there, plus the given starts (e.g.
// the cell centre).
func Solve(ranges []Range, h float64, starts ...[2]float64) (Solution, error) {
	if len(ranges) < 3 {
		return Solution{}, ErrTooFewRanges
	}
	closest := 0
	for i, r := range ranges {
		if r.Metres < ranges[closest].Metres {
			closest = i
		}
	}
	sat := ranges[closest].Satellite
	subLat, subLon, _ := ToGeodetic(sat)
	all := append([][2]float64{{subLat, subLon}}, starts...)
	// Either side of the track: across the satellite's motion between the
	// neighbouring ranges.
	other := ranges[min(closest+1, len(ranges)-1)].Satellite
	if closest+1 >= len(ranges) {
		other = ranges[max(closest-1, 0)].Satellite
	}
	track := other.Sub(sat)
	if n := track.Norm(); n > 0 {
		up := Geodetic(subLat, subLon, 0)
		up = up.Scale(1 / up.Norm())
		across := track.Cross(up)
		across = across.Scale(startOffset / across.Norm())
		ground := Geodetic(subLat, subLon, h)
		for _, s := range []float64{1, -1} {
			lat, lon, _ := ToGeodetic(ground.Add(across.Scale(s)))
			all = append(all, [2]float64{lat, lon})
		}
	}
	var fixes, open []Fix // converged; stopped short of a minimum
	try := func(lat, lon float64) {
		f, ok := gaussNewton(ranges, h, lat, lon)
		if !ok {
			if f.RMS > 0 {
				open = append(open, f)
			}
			return
		}
		for i := range fixes {
			if surfaceDistance(fixes[i], f) < distinctFix {
				if f.RMS < fixes[i].RMS {
					fixes[i] = f
				}
				return
			}
		}
		fixes = append(fixes, f)
	}
	for _, s := range all {
		try(s[0], s[1])
	}
	if len(fixes) == 0 {
		return Solution{}, ErrNoConvergence
	}
	slices.SortFunc(fixes, func(a, b Fix) int { return cmpFloat(a.RMS, b.RMS) })
	// One pass fits the mirror image of the UE across the ground track
	// nearly as well until the pass matures: look for it from the mirror of
	// the best fix too, so that it is not missed when no start lies on its
	// side.
	if m, ok := mirror(ranges, fixes[0]); ok {
		try(m[0], m[1])
		slices.SortFunc(fixes, func(a, b Fix) int { return cmpFloat(a.RMS, b.RMS) })
	}
	sol := Solution{Best: fixes[0]}
	floor := math.Max(fixes[0].RMS, 1)
	for _, f := range fixes[1:] {
		if f.RMS <= ambiguityRatio*floor {
			sol.Alternatives = append(sol.Alternatives, f)
		}
	}
	// A start that stopped short of a minimum but already fits about as
	// well somewhere else is an alternative as much as a converged one.
	for _, f := range open {
		if f.RMS <= ambiguityRatio*floor && surfaceDistance(f, fixes[0]) >= distinctFix {
			sol.Alternatives = append(sol.Alternatives, f)
		}
	}
	sol.Ambiguous = len(sol.Alternatives) > 0
	return sol, nil
}

// mirror is the reflection of a fix across the plane of the satellite's
// track over the ranges (through the Earth's centre), as latitude and
// longitude.
func mirror(ranges []Range, f Fix) ([2]float64, bool) {
	n := ranges[0].Satellite.Cross(ranges[len(ranges)-1].Satellite)
	if n.Norm() == 0 {
		return [2]float64{}, false
	}
	n = n.Scale(1 / n.Norm())
	p := Geodetic(f.Latitude, f.Longitude, f.Height)
	m := p.Sub(n.Scale(2 * p.Dot(n)))
	lat, lon, _ := ToGeodetic(m)
	return [2]float64{lat, lon}, true
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func surfaceDistance(a, b Fix) float64 {
	return Geodetic(a.Latitude, a.Longitude, a.Height).Sub(Geodetic(b.Latitude, b.Longitude, b.Height)).Norm()
}

// gaussNewton solves for the east and north offsets of the UE in the local
// tangent plane, moving back onto the ellipsoid after every step, which
// keeps the poles regular. Steps are damped (Levenberg-Marquardt): a step
// is taken only when it lowers the weighted residual, so a UE close to the
// ground track, where the across-track direction is nearly singular, does
// not swing from one side of the track to the other.
func gaussNewton(ranges []Range, h, lat, lon float64) (Fix, bool) {
	f := Fix{Height: h, Ranges: len(ranges)}
	first, last := ranges[0].Time, ranges[0].Time
	for _, r := range ranges {
		if r.Time.Before(first) {
			first = r.Time
		}
		if r.Time.After(last) {
			last = r.Time
		}
	}
	f.Span = last.Sub(first)
	n, b, cost := normalEquations(ranges, h, lat, lon)
	lambda := 1e-6
	converged := false
	for it := range maxIterations {
		f.Iterations = it + 1
		if lambda > 1e12 {
			// No step lowers the residual: at the minimum to rounding.
			converged = true
			break
		}
		a := [2][2]float64{{n[0][0] * (1 + lambda), n[0][1]}, {n[1][0], n[1][1] * (1 + lambda)}}
		det := a[0][0]*a[1][1] - a[0][1]*a[1][0]
		if det <= 0 || math.IsNaN(det) {
			return f, false
		}
		de := (a[1][1]*b[0] - a[0][1]*b[1]) / det
		dn := (a[0][0]*b[1] - a[1][0]*b[0]) / det
		// Damp steps longer than 500 km: far starts approach in stages.
		if l := math.Hypot(de, dn); l > 5e5 {
			de, dn = de*5e5/l, dn*5e5/l
		}
		east, north := enu(lat, lon)
		p := Geodetic(lat, lon, h).Add(east.Scale(de)).Add(north.Scale(dn))
		nlat, nlon, _ := ToGeodetic(p)
		nn, nb, ncost := normalEquations(ranges, h, nlat, nlon)
		if ncost > cost {
			lambda *= 10
			continue
		}
		drop := cost - ncost
		lat, lon, n, b, cost = nlat, nlon, nn, nb, ncost
		lambda = math.Max(lambda/10, 1e-9)
		if math.Hypot(de, dn) < stepTolerance || drop <= 1e-12*cost {
			converged = true
			break
		}
	}
	f.Latitude, f.Longitude = lat, lon
	x := Geodetic(lat, lon, h)
	sum := 0.0
	for _, r := range ranges {
		res := r.Metres - r.Satellite.Sub(x).Norm()
		sum += res * res
	}
	f.RMS = math.Sqrt(sum / float64(len(ranges)))
	f.SemiMajor, f.SemiMinor, f.Orientation = ellipse(n, f.RMS, ranges)
	return f, converged
}

// normalEquations returns, at a point, the weighted normal matrix J'WJ and
// right side J'Wr of the ranges in east and north, and the weighted sum of
// squared residuals.
func normalEquations(ranges []Range, h, lat, lon float64) (n [2][2]float64, b [2]float64, cost float64) {
	x := Geodetic(lat, lon, h)
	east, north := enu(lat, lon)
	for _, r := range ranges {
		d := r.Satellite.Sub(x)
		rho := d.Norm()
		u := d.Scale(1 / rho)
		w := 1 / math.Pow(sigmaOf(r), 2)
		// d rho / d east = -u . east
		j := [2]float64{-u.Dot(east), -u.Dot(north)}
		res := r.Metres - rho
		cost += w * res * res
		for a := range 2 {
			b[a] += w * j[a] * res
			for c := range 2 {
				n[a][c] += w * j[a] * j[c]
			}
		}
	}
	return n, b, cost
}

func sigmaOf(r Range) float64 {
	if r.Sigma > 0 {
		return r.Sigma
	}
	return defaultSigma
}

// ellipse is the 1-sigma error ellipse of the east-north normal matrix. The
// weights already carry the ranges' sigmas; when the fit is worse than they
// say (RMS above the weighted mean sigma) the covariance is scaled up.
func ellipse(n [2][2]float64, rms float64, ranges []Range) (major, minor, orientation float64) {
	det := n[0][0]*n[1][1] - n[0][1]*n[1][0]
	cee, cnn, cen := n[1][1]/det, n[0][0]/det, -n[0][1]/det
	mean := 0.0
	for _, r := range ranges {
		mean += sigmaOf(r)
	}
	mean /= float64(len(ranges))
	if scale := rms / mean; scale > 1 {
		cee, cnn, cen = cee*scale*scale, cnn*scale*scale, cen*scale*scale
	}
	tr, d := cee+cnn, cee*cnn-cen*cen
	disc := math.Sqrt(math.Max(tr*tr/4-d, 0))
	l1, l2 := tr/2+disc, math.Max(tr/2-disc, 0)
	// Major axis direction (east, north) and its angle from north.
	theta := 0.5 * math.Atan2(2*cen, cnn-cee) // from north towards east
	orientation = math.Mod(theta*180/math.Pi+360, 180)
	return math.Sqrt(l1), math.Sqrt(l2), orientation
}

// RadiusFor is the radius of the circle that holds the UE with the given
// confidence in percent, for a 2D Gaussian whose largest 1-sigma axis is
// sigma.
func RadiusFor(sigma float64, confidence int32) float64 {
	p := math.Min(math.Max(float64(confidence)/100, 0.01), 0.999)
	return sigma * math.Sqrt(-2*math.Log(1-p))
}
