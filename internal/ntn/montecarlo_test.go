// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package ntn

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// randomPass is a circular orbit whose ground track passes within 1000 km
// of a random UE, at 500 to 1500 km altitude and any inclination, given as
// an ECEF ephemeris; the rounds are every 2 s while the satellite is 10
// degrees or more above the UE's horizon.
func randomPass(t *testing.T, rng *rand.Rand, sigma float64) (ue Vec3, lat, lon float64, all []Range) {
	t.Helper()
	lat = math.Asin(rng.Float64()*2-1) * 180 / math.Pi // uniform on the sphere
	lon = rng.Float64()*360 - 180
	ue = Geodetic(lat, lon, 0)
	up := ue.Scale(1 / ue.Norm())
	// Orbit plane: a random normal at an angle from the UE direction that
	// puts the ground track within about 1000 km of it.
	alt := 500e3 + rng.Float64()*1000e3
	r := semiMajor + alt
	off := (rng.Float64()*2 - 1) * 1000e3 / semiMajor // cross-track angle, rad
	a := Vec3{rng.NormFloat64(), rng.NormFloat64(), rng.NormFloat64()}
	a = a.Sub(up.Scale(a.Dot(up)))
	a = a.Scale(1 / a.Norm())                                // in the UE's horizontal plane
	n := up.Scale(math.Sin(off)).Add(a.Scale(math.Cos(off))) // plane normal
	// In-plane basis: e1 closest to the UE, e2 along the motion.
	e1 := up.Sub(n.Scale(up.Dot(n)))
	e1 = e1.Scale(1 / e1.Norm())
	e2 := n.Cross(e1)
	speed := math.Sqrt(Mu / r)
	// Epoch 900 s before the closest approach: the satellite is below the
	// horizon there for every altitude used.
	w := speed / r
	epoch := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	phase := -900 * w
	pos := e1.Scale(r * math.Cos(phase)).Add(e2.Scale(r * math.Sin(phase)))
	vel := e1.Scale(-speed * math.Sin(phase)).Add(e2.Scale(speed * math.Cos(phase)))
	// Inertial at the epoch is ECEF at the epoch: the ECEF velocity takes
	// the Earth's rotation out.
	o := Orbit{Epoch: epoch, Position: pos, Velocity: vel.Sub(Vec3{0, 0, OmegaEarth}.Cross(pos))}
	for s := 0.0; s <= 1800; s += 2 {
		at := epoch.Add(time.Duration(s * float64(time.Second)))
		sat, err := o.At(at)
		if err != nil {
			t.Fatal(err)
		}
		d := sat.Sub(ue)
		if el := math.Asin(d.Dot(up)/d.Norm()) * 180 / math.Pi; el < 10 {
			if len(all) > 0 {
				break
			}
			continue
		}
		all = append(all, Range{Time: at, Satellite: sat, Metres: d.Norm() + rng.NormFloat64()*sigma, Sigma: sigma})
	}
	return ue, lat, lon, all
}

// Over random geometries and arcs: a fix the solver calls unambiguous is
// the UE and not its mirror across the ground track, and the reported
// uncertainty holds the UE about as often as it says.
func TestSolveMonteCarlo(t *testing.T) {
	if testing.Short() {
		t.Skip("Monte Carlo")
	}
	const sigma = 20.0
	rng := rand.New(rand.NewPCG(11, 12))
	var trials, unambiguous, ambiguous, wrongSide, within68, within95, noFix int
	for trials < 600 {
		_, lat, lon, all := randomPass(t, rng, sigma)
		if len(all) < 30 {
			continue
		}
		trials++
		// A random arc from the rise: 40 s up to the whole pass.
		n := 20 + rng.IntN(len(all)-19)
		sol, err := Solve(all[:n], 0)
		if err != nil {
			noFix++
			continue
		}
		e := errorOf(sol.Best, lat, lon)
		if sol.Ambiguous {
			ambiguous++
			continue
		}
		unambiguous++
		if e > 5000 && e > 10*sol.Best.SemiMajor {
			wrongSide++
			t.Logf("unambiguous but %.0f m off: UE %.3f %.3f, %d rounds, 1-sigma %.0f m, rms %.1f, alternatives %d",
				e, lat, lon, n, sol.Best.SemiMajor, sol.Best.RMS, len(sol.Alternatives))
		}
		if e <= RadiusFor(sol.Best.SemiMajor, 68) {
			within68++
		}
		if e <= RadiusFor(sol.Best.SemiMajor, 95) {
			within95++
		}
	}
	p68 := float64(within68) / float64(unambiguous)
	p95 := float64(within95) / float64(unambiguous)
	t.Logf("%d trials: %d unambiguous, %d ambiguous, %d no fix; wrong side %d; within the 68%% radius %.1f%%, 95%% radius %.1f%%",
		trials, unambiguous, ambiguous, noFix, wrongSide, 100*p68, 100*p95)
	if wrongSide > 0 {
		t.Errorf("%d unambiguous fixes on the wrong side of the track", wrongSide)
	}
	if p68 < 0.66 || p95 < 0.93 {
		t.Errorf("uncertainty too small: %.1f%% within the 68%% radius, %.1f%% within the 95%% radius", 100*p68, 100*p95)
	}
}
