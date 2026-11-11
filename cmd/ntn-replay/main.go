// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command ntn-replay solves recorded NTN Multi-RTT rounds offline with the
// LMF's solver, for checking a run against a known UE position.
//
//	ntn-replay -truth 90,0 -spans 148,300,718 < rounds.txt
//
// Each input line is: unix time, range in metres, satellite ECEF x y z.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Shiva-Marshall/tossi-lmf/internal/ntn"
)

func main() {
	truth := flag.String("truth", "90,0,0", "UE latitude,longitude[,height]")
	spans := flag.String("spans", "", "comma separated spans in seconds (default: all rounds)")
	sigma := flag.Float64("sigma", 30, "range sigma in metres")
	confidence := flag.Int("confidence", 68, "confidence of the reported radius, percent")
	flag.Parse()

	t := parseFloats(*truth)
	for len(t) < 3 {
		t = append(t, 0)
	}
	ue := ntn.Geodetic(t[0], t[1], t[2])

	var ranges []ntn.Range
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		f := parseFloats(strings.ReplaceAll(sc.Text(), " ", ","))
		if len(f) < 5 {
			continue
		}
		sec, frac := math.Modf(f[0])
		ranges = append(ranges, ntn.Range{
			Time:      time.Unix(int64(sec), int64(frac*1e9)),
			Metres:    f[1],
			Satellite: ntn.Vec3{f[2], f[3], f[4]},
			Sigma:     *sigma,
		})
	}
	if len(ranges) == 0 {
		fmt.Fprintln(os.Stderr, "no rounds on stdin")
		os.Exit(1)
	}
	want := parseFloats(*spans)
	if len(want) == 0 {
		want = []float64{ranges[len(ranges)-1].Time.Sub(ranges[0].Time).Seconds()}
	}
	for _, s := range want {
		var m []ntn.Range
		for _, r := range ranges {
			if r.Time.Sub(ranges[0].Time).Seconds() <= s+0.5 {
				m = append(m, r)
			}
		}
		sol, err := ntn.Solve(m, t[2])
		if err != nil {
			fmt.Printf("span %4.0f s rounds %3d: %v\n", s, len(m), err)
			continue
		}
		b := sol.Best
		e := ntn.Geodetic(b.Latitude, b.Longitude, b.Height).Sub(ue).Norm()
		fmt.Printf("span %4.0f s rounds %3d: error %8.1f m  radius %6.0f m  1-sigma %6.0f x %4.1f m  rms %5.1f m  ambiguous %v",
			s, len(m), e, ntn.RadiusFor(b.SemiMajor, int32(*confidence)), b.SemiMajor, b.SemiMinor, b.RMS, sol.Ambiguous)
		if len(sol.Alternatives) > 0 {
			a := sol.Alternatives[0]
			fmt.Printf("  alt err %.0f m rms %.1f", ntn.Geodetic(a.Latitude, a.Longitude, a.Height).Sub(ue).Norm(), a.RMS)
		}
		fmt.Println()
	}
}

func parseFloats(s string) []float64 {
	var out []float64
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bad number %q\n", f)
			os.Exit(2)
		}
		out = append(out, v)
	}
	return out
}
