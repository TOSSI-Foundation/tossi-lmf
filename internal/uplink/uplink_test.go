// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package uplink

import (
	"math"
	"math/rand/v2"
	"testing"
)

// rtoaReport maps a time in Tc to the report value as the TS 38.133 table
// does: 0 below -985024 Tc; below zero value v holds [low, low+2^k), from
// zero up (low, low+2^k], with low = (v-1) 2^k - 985024; the top value
// above +985024 Tc.
func rtoaReport(tc float64, k int) int {
	step := float64(int(1) << k)
	switch {
	case tc < -rtoaHalfRange:
		return 0
	case tc > rtoaHalfRange:
		return (2*rtoaHalfRange)>>k + 1
	case tc < 0:
		return int(math.Floor((tc+rtoaHalfRange)/step)) + 1
	}
	return int(math.Ceil((tc + rtoaHalfRange) / step)) // (low, low+step]
}

func TestRTOASeconds(t *testing.T) {
	for k := range 6 {
		step := float64(int(1) << k)
		for _, tc := range []float64{-985024, -123456.4, -1, -0.5, 0.25, 1, 2047, 777777, 985024} {
			v := rtoaReport(tc, k)
			got, ok := RTOASeconds(k, v)
			if !ok {
				t.Fatalf("k %d %v Tc: out of range", k, tc)
			}
			if math.Abs(got/Tc-tc) > step/2+1e-9 {
				t.Errorf("k %d: %v Tc (value %d) read back as %v Tc", k, tc, v, got/Tc)
			}
		}
		if _, ok := RTOASeconds(k, 0); ok {
			t.Errorf("k %d: value 0 accepted", k)
		}
		if _, ok := RTOASeconds(k, rtoaReport(2e6, k)); ok {
			t.Errorf("k %d: top value accepted", k)
		}
	}
	if _, ok := RTOASeconds(6, 10); ok {
		t.Error("k 6 accepted")
	}
}

// Rows of tables 13.2.1-1, -2 and -6 (k = 0, 1, 5) next to the zero
// crossing and at the ends: the value reads back as the interval centre.
func TestRTOASecondsTableRows(t *testing.T) {
	for _, c := range []struct {
		k, value int
		centre   float64 // Tc
	}{
		{0, 1, -985023.5},
		{0, 2, -985022.5},
		{0, 985023, -1.5},
		{0, 985024, -0.5},
		{0, 985025, 0.5},
		{0, 985026, 1.5},
		{0, 1970048, 985023.5},
		{1, 1, -985023},
		{1, 492512, -1},
		{1, 492513, 1},
		{1, 985024, 985023},
		{5, 1, -985008},
		{5, 30782, -16},
		{5, 30783, 16},
	} {
		got, ok := RTOASeconds(c.k, c.value)
		if !ok || math.Abs(got/Tc-c.centre) > 1e-6 {
			t.Errorf("k %d value %d: %v Tc, want %v", c.k, c.value, got/Tc, c.centre)
		}
	}
}

// Any time in range, reported and read back, is within half a step.
func TestRTOASecondsProperty(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 200000 {
		k := r.IntN(6)
		tc := (r.Float64()*2 - 1) * rtoaHalfRange
		got, ok := RTOASeconds(k, rtoaReport(tc, k))
		if !ok || math.Abs(got/Tc-tc) > float64(int(1)<<k)/2+1e-6 {
			t.Fatalf("k %d: %v Tc read back as %v Tc", k, tc, got/Tc)
		}
	}
}

func TestBearing(t *testing.T) {
	alpha := 900
	cases := []struct {
		az    int
		alpha *int
		want  float64
	}{
		{0, nil, 0}, {900, nil, 270}, {2700, nil, 90}, {450, &alpha, 225}, {3599, nil, 0.1},
	}
	for _, c := range cases {
		if got := Bearing(c.az, c.alpha); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("Bearing(%d) = %v, want %v", c.az, got, c.want)
		}
	}
}

const lat0, lon0 = 52.52, 13.405

// site places a TRP east and north of the reference point, in metres.
func site(east, north float64) (float64, float64) {
	return lat0 + north/earthRadius*180/math.Pi, lon0 + east/(earthRadius*math.Cos(lat0*math.Pi/180))*180/math.Pi
}

func distance(lat1, lon1, lat2, lon2 float64) float64 {
	k := math.Cos(lat0 * math.Pi / 180)
	return math.Hypot((lon1-lon2)*math.Pi/180*earthRadius*k, (lat1-lat2)*math.Pi/180*earthRadius)
}

func rtoaObservations(trps [][2]float64, ueLat, ueLon, offset, noise float64, rng *rand.Rand) []Observation {
	obs := make([]Observation, 0, len(trps))
	for _, s := range trps {
		lat, lon := site(s[0], s[1])
		d := distance(lat, lon, ueLat, ueLon) + noise*rng.NormFloat64()
		rtoa := offset + d/speedOfLight
		obs = append(obs, Observation{Latitude: lat, Longitude: lon, RTOA: &rtoa, TimingSigma: math.Max(noise, 0.5)})
	}
	return obs
}

func TestTDOA(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	square := [][2]float64{{0, 0}, {800, 0}, {0, 800}, {800, 800}}
	triangle := [][2]float64{{0, 0}, {900, 100}, {300, 900}}
	cases := []struct {
		name        string
		trps        [][2]float64
		east, north float64
		noise       float64
		within      float64
	}{
		{"four TRPs exact", square, 230, 510, 0, 0.5},
		{"four TRPs 3 m noise", square, 600, 150, 3, 15},
		{"three TRPs exact", triangle, 400, 350, 0, 0.5},
		{"outside the square", square, 1100, 400, 0, 1},
	}
	for _, c := range cases {
		ueLat, ueLon := site(c.east, c.north)
		est, err := TDOA(rtoaObservations(c.trps, ueLat, ueLon, 3.2e-4, c.noise, rng), 68)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d := distance(est.Latitude, est.Longitude, ueLat, ueLon); d > c.within {
			t.Errorf("%s: %.2f m off", c.name, d)
		}
		if est.Horizontal < minUncertainty || est.Confidence != 68 {
			t.Errorf("%s: uncertainty %v confidence %d", c.name, est.Horizontal, est.Confidence)
		}
	}
}

func TestTDOAUncertaintyCoversTheError(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	square := [][2]float64{{0, 0}, {800, 0}, {0, 800}, {800, 800}, {400, -300}}
	inside, runs := 0, 400
	for range runs {
		ueLat, ueLon := site(300+200*rng.Float64(), 300+200*rng.Float64())
		est, err := TDOA(rtoaObservations(square, ueLat, ueLon, 1e-5, 5, rng), 68)
		if err != nil {
			t.Fatal(err)
		}
		if distance(est.Latitude, est.Longitude, ueLat, ueLon) <= est.Horizontal {
			inside++
		}
	}
	// The circle is drawn round the largest axis, so it holds at least the
	// stated 68 percent.
	if share := float64(inside) / float64(runs); share < 0.66 {
		t.Errorf("only %.0f%% of the true positions inside the 68%% circle", 100*share)
	}
}

func TestTDOANeedsThree(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	ueLat, ueLon := site(100, 100)
	obs := rtoaObservations([][2]float64{{0, 0}, {500, 0}}, ueLat, ueLon, 0, 0, rng)
	obs = append(obs, Observation{Latitude: lat0, Longitude: lon0}) // no RTOA
	if _, err := TDOA(obs, 68); err != ErrTooFew {
		t.Errorf("err %v", err)
	}
}

func TestTDOACollinearTRPs(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	ueLat, ueLon := site(300, 0)
	obs := rtoaObservations([][2]float64{{0, 0}, {500, 0}, {1000, 0}}, ueLat, ueLon, 0, 0, rng)
	if _, err := TDOA(obs, 68); err == nil {
		t.Error("collinear TRPs with the UE on their line gave a fix")
	}
}

func bearingTo(fromLat, fromLon, toLat, toLon float64) float64 {
	k := math.Cos(lat0 * math.Pi / 180)
	dx := (toLon - fromLon) * math.Pi / 180 * earthRadius * k
	dy := (toLat - fromLat) * math.Pi / 180 * earthRadius
	return math.Mod(math.Atan2(dx, dy)*180/math.Pi+360, 360)
}

func TestAoACrossing(t *testing.T) {
	ueLat, ueLon := site(250, 400)
	var obs []Observation
	for _, s := range [][2]float64{{0, 0}, {700, 0}, {300, 900}} {
		lat, lon := site(s[0], s[1])
		b := bearingTo(lat, lon, ueLat, ueLon)
		obs = append(obs, Observation{Latitude: lat, Longitude: lon, Bearing: &b, AngleSigma: 1})
	}
	est, err := AoA(obs, 500, 68)
	if err != nil {
		t.Fatal(err)
	}
	if d := distance(est.Latitude, est.Longitude, ueLat, ueLon); d > 0.5 {
		t.Errorf("%.2f m off", d)
	}
	if est.Arc != nil || est.Horizontal < minUncertainty {
		t.Errorf("estimate %+v", est)
	}
}

func TestAoABehindTheTRPs(t *testing.T) {
	var obs []Observation
	for _, s := range [][3]float64{{0, 0, 180}, {500, 0, 180}} {
		lat, lon := site(s[0], s[1])
		b := s[2] - 10*(s[0]/500-0.5) // both look south and apart: the lines cross north
		obs = append(obs, Observation{Latitude: lat, Longitude: lon, Bearing: &b, AngleSigma: 1})
	}
	if _, err := AoA(obs, 500, 68); err != ErrGeometry {
		t.Errorf("err %v", err)
	}
}

func TestAoASingleBearingIsASector(t *testing.T) {
	b := 10.0
	est, err := AoA([]Observation{{Latitude: lat0, Longitude: lon0, Bearing: &b, AngleSigma: 4}}, 300, 68)
	if err != nil {
		t.Fatal(err)
	}
	if est.Arc == nil || est.Arc.OffsetAngle != 2 || est.Arc.IncludedAngle != 16 || est.Arc.OuterRadius != 300 || est.Horizontal != 300 {
		t.Errorf("estimate %+v arc %+v", est, est.Arc)
	}
	if _, err := AoA(nil, 300, 68); err != ErrTooFew {
		t.Errorf("err %v", err)
	}
}

// Antennas 30 m above the UE: a 2D fit is biased at short range, the 3D
// distances are not.
func TestTDOAWithAntennaHeights(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 12))
	trps := [][2]float64{{0, 0}, {300, 0}, {0, 300}, {300, 300}}
	ueLat, ueLon := site(60, 90)
	obs := rtoaObservations(trps, ueLat, ueLon, 1e-6, 0, rng)
	for i := range obs {
		d := distance(obs[i].Latitude, obs[i].Longitude, ueLat, ueLon)
		*obs[i].RTOA = 1e-6 + math.Hypot(d, 30)/speedOfLight
	}
	flat, err := TDOA(obs, 68)
	if err != nil {
		t.Fatal(err)
	}
	for i := range obs {
		obs[i].Height = 30
	}
	est, err := TDOA(obs, 68)
	if err != nil {
		t.Fatal(err)
	}
	if d := distance(est.Latitude, est.Longitude, ueLat, ueLon); d > 0.5 {
		t.Errorf("3D fit %.2f m off", d)
	}
	if d := distance(flat.Latitude, flat.Longitude, ueLat, ueLon); d < 1 {
		t.Errorf("2D fit only %.2f m off: the test does not show the height effect", d)
	}
}

// One TRP sees the UE through a wall: its arrival is 60 m late. With six
// TRPs it is found and dropped.
func TestTDOARejectsNLOSOutlier(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 14))
	trps := [][2]float64{{0, 0}, {600, 0}, {0, 600}, {600, 600}, {300, -200}, {-200, 300}}
	ueLat, ueLon := site(250, 280)
	obs := rtoaObservations(trps, ueLat, ueLon, 2e-6, 1, rng)
	*obs[3].RTOA += 60 / speedOfLight
	fit, err := TDOAFit(obs, 68)
	if err != nil {
		t.Fatal(err)
	}
	if len(fit.Dropped) != 1 || fit.Dropped[0] != 3 || !math.IsNaN(fit.Residuals[3]) {
		t.Fatalf("dropped %v residuals %v", fit.Dropped, fit.Residuals)
	}
	if d := distance(fit.Estimate.Latitude, fit.Estimate.Longitude, ueLat, ueLon); d > 5 {
		t.Errorf("%.2f m off", d)
	}
	if fit.RMS > 3 {
		t.Errorf("RMS %.2f after rejection", fit.RMS)
	}
	// With four TRPs nothing can be told apart: nothing is dropped.
	fit, err = TDOAFit(obs[:4], 68)
	if err != nil || len(fit.Dropped) != 0 {
		t.Errorf("four TRPs: dropped %v err %v", fit.Dropped, err)
	}
}

func TestCombineRounds(t *testing.T) {
	// True ranges 0, 100, 250 m; every round adds its own UE offset and
	// 3 m noise; TRP "d" is missing from one round.
	rng := rand.New(rand.NewPCG(15, 16))
	truth := map[string]float64{"a": 0, "b": 100, "c": 250}
	var rounds []map[string]float64
	for k := range 50 {
		offset := 1000 * rng.Float64()
		r := map[string]float64{}
		for key, v := range truth {
			r[key] = v + offset + 3*rng.NormFloat64()
		}
		if k != 7 {
			r["d"] = 42 + offset
		}
		rounds = append(rounds, r)
	}
	got, n := CombineRounds(rounds)
	if n != 50 || len(got) != 3 {
		t.Fatalf("%d rounds, %v", n, got)
	}
	// Differences survive, the noise drops by sqrt(50).
	if d := got["b"] - got["a"]; math.Abs(d-100) > 2 {
		t.Errorf("b - a = %.2f", d)
	}
	if d := got["c"] - got["a"]; math.Abs(d-250) > 2 {
		t.Errorf("c - a = %.2f", d)
	}
	if got, _ := CombineRounds(nil); got != nil {
		t.Error("no rounds gave values")
	}
}
