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

func TestGeodeticRoundTrip(t *testing.T) {
	for _, c := range [][3]float64{{0, 0, 0}, {52.52, 13.405, 40}, {-33.9, 151.2, 0}, {90, 0, 0}, {-90, 0, 100}, {89.999, -179.9, 5}} {
		lat, lon, h := ToGeodetic(Geodetic(c[0], c[1], c[2]))
		if math.Abs(lat-c[0]) > 1e-9 || math.Abs(h-c[2]) > 1e-3 || (math.Abs(c[0]) < 90 && math.Abs(lon-c[1]) > 1e-9) {
			t.Errorf("%v -> %v %v %v", c, lat, lon, h)
		}
	}
	if p := Geodetic(90, 0, 0); math.Abs(p[2]-6356752.314) > 0.01 {
		t.Errorf("pole %v", p)
	}
}

// The testbed's satellite (the OCUDU NTN gNB's ephemeris_info_ecef): a
// 600 km circular polar orbit at the rising horizon of the North Pole.
var testOrbit = Orbit{
	Epoch:    time.Date(2026, 11, 11, 17, 23, 42, 0, time.UTC),
	Position: Vec3{0, -2826323.2, 6356752.3},
	Velocity: Vec3{0, 6916.62, 3075.25},
}

// integrate propagates the inertial two-body problem numerically (RK4, 0.1 s
// steps), as an independent check of the universal variable solution.
func integrate(r, v Vec3, dt float64) Vec3 {
	acc := func(p Vec3) Vec3 { return p.Scale(-Mu / math.Pow(p.Norm(), 3)) }
	h := 0.1
	for t := 0.0; t < dt-1e-9; t += h {
		k1r, k1v := v, acc(r)
		k2r, k2v := v.Add(k1v.Scale(h/2)), acc(r.Add(k1r.Scale(h/2)))
		k3r, k3v := v.Add(k2v.Scale(h/2)), acc(r.Add(k2r.Scale(h/2)))
		k4r, k4v := v.Add(k3v.Scale(h)), acc(r.Add(k3r.Scale(h)))
		r = r.Add(k1r.Add(k2r.Scale(2)).Add(k3r.Scale(2)).Add(k4r).Scale(h / 6))
		v = v.Add(k1v.Add(k2v.Scale(2)).Add(k3v.Scale(2)).Add(k4v).Scale(h / 6))
	}
	return r
}

func TestOrbitPropagation(t *testing.T) {
	p, err := testOrbit.At(testOrbit.Epoch)
	if err != nil || p.Sub(testOrbit.Position).Norm() > 1e-6 {
		t.Fatalf("at epoch %v %v", p, err)
	}
	// The ephemeris velocity is Earth-fixed: the inertial velocity adds the
	// Earth's rotation (as OCUDU's ECEF to ECI conversion does).
	v0 := testOrbit.Velocity.Add(Vec3{0, 0, OmegaEarth}.Cross(testOrbit.Position))
	for _, dt := range []float64{1, 60, 384, 769} {
		got, atErr := testOrbit.At(testOrbit.Epoch.Add(time.Duration(dt * float64(time.Second))))
		if atErr != nil {
			t.Fatal(atErr)
		}
		want := rotateZ(integrate(testOrbit.Position, v0, dt), -OmegaEarth*dt)
		if d := got.Sub(want).Norm(); d > 0.5 {
			t.Errorf("dt %v: %v m from the integrated orbit", dt, d)
		}
	}
	// Speed over the first second matches the ephemeris velocity.
	p1, err := testOrbit.At(testOrbit.Epoch.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if v := p1.Sub(testOrbit.Position).Norm(); math.Abs(v-testOrbit.Velocity.Norm()) > 5 {
		t.Errorf("speed %v vs %v", v, testOrbit.Velocity.Norm())
	}
}

// pass makes ranges to a UE every step seconds from t0 to t1 after the
// epoch, with Gaussian noise of sigma metres.
func pass(t *testing.T, ue Vec3, t0, t1, step, sigma float64, rng *rand.Rand) []Range {
	t.Helper()
	var out []Range
	for s := t0; s <= t1; s += step {
		at := testOrbit.Epoch.Add(time.Duration(s * float64(time.Second)))
		sat, err := testOrbit.At(at)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, Range{Time: at, Satellite: sat, Metres: sat.Sub(ue).Norm() + rng.NormFloat64()*sigma, Sigma: sigma})
	}
	return out
}

func errorOf(f Fix, lat, lon float64) float64 {
	return Geodetic(f.Latitude, f.Longitude, 0).Sub(Geodetic(lat, lon, 0)).Norm()
}

// The whole pass over the pole: horizon at the epoch, zenith at 384 s.
func TestSolveTestbedPass(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	ue := Geodetic(90, 0, 0)
	for _, c := range []struct {
		t1    float64
		limit float64 // metres
	}{
		{300, 20000},
		{450, 2000},
		{700, 1000},
	} {
		sol, err := Solve(pass(t, ue, 2, c.t1, 2, 20, rng), 0)
		if err != nil {
			t.Fatal(err)
		}
		e := errorOf(sol.Best, 90, 0)
		t.Logf("pass to %3.0f s: error %7.0f m, 1-sigma %6.0f x %3.0f m, rms %4.1f m, ambiguous %v (%d alternatives)",
			c.t1, e, sol.Best.SemiMajor, sol.Best.SemiMinor, sol.Best.RMS, sol.Ambiguous, len(sol.Alternatives))
		if e > c.limit {
			t.Errorf("pass to %v s: error %v m", c.t1, e)
		}
	}
}

// A UE off the ground track: a full pass resolves the side of the track.
func TestSolveOffTrack(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	lat, lon := 87.0, 30.0 // about 330 km from the pole
	sol, err := Solve(pass(t, Geodetic(lat, lon, 0), 2, 700, 2, 20, rng), 0)
	if err != nil {
		t.Fatal(err)
	}
	if e := errorOf(sol.Best, lat, lon); e > 200 || sol.Ambiguous {
		t.Errorf("error %v m, ambiguous %v, alternatives %+v", e, sol.Ambiguous, sol.Alternatives)
	}
}

// A short arc of a pass fits the mirror image across the ground track as
// well: the fix is reported ambiguous.
func TestSolveShortArcIsAmbiguous(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	sol, err := Solve(pass(t, Geodetic(87, 30, 0), 2, 60, 2, 20, rng), 0)
	if err != nil {
		t.Fatal(err)
	}
	if !sol.Ambiguous {
		t.Errorf("60 s arc not ambiguous: %+v", sol.Best)
	}
}

func TestSolveTooFew(t *testing.T) {
	if _, err := Solve(make([]Range, 2), 0); err != ErrTooFewRanges {
		t.Errorf("err %v", err)
	}
}

func TestRadiusFor(t *testing.T) {
	// 39.35 % of a 2D Gaussian lies within 1 sigma.
	if r := RadiusFor(100, 39); math.Abs(r-99) > 2 {
		t.Errorf("radius %v", r)
	}
	if r := RadiusFor(100, 95); math.Abs(r-244.8) > 1 {
		t.Errorf("radius %v", r)
	}
}
