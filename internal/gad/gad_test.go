// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package gad

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
)

// TS 23.032 clause 6.2: r = 10((1.1)^K - 1); the value is rounded up to the
// next code.
func TestQuantizeHorizontal(t *testing.T) {
	code := func(k float64) float64 { return math.Round(10*(math.Pow(1.1, k)-1)*1000) / 1000 }
	cases := []struct{ in, want float64 }{
		{0, 0},
		{1, code(1)},         // exactly code 1
		{1.01, code(2)},      // just above code 1
		{300, code(37)},      // code 36 is 299.1 m, code 37 is 330.1 m
		{code(57), code(57)}, // a code maps to itself
		{1e7, code(127)},     // beyond the last code
	}
	for _, c := range cases {
		if got := QuantizeHorizontal(c.in); got != c.want {
			t.Errorf("QuantizeHorizontal(%v) = %v, want %v", c.in, got, c.want)
		}
		if got := QuantizeHorizontal(c.in); got < c.in && c.in < code(127) {
			t.Errorf("QuantizeHorizontal(%v) = %v is below the input", c.in, got)
		}
	}
}

// TS 23.032 clause 6.4: h = 45((1.025)^K - 1).
func TestQuantizeVertical(t *testing.T) {
	got := QuantizeVertical(20)
	k := math.Ceil(math.Log(20/45.0+1) / math.Log(1.025))
	if want := math.Round(45*(math.Pow(1.025, k)-1)*1000) / 1000; got != want || got < 20 {
		t.Fatalf("QuantizeVertical(20) = %v, want %v", got, want)
	}
}

func TestShapeSelection(t *testing.T) {
	altitude := 40.0
	e := Estimate{Latitude: 52.5, Longitude: 13.4, Horizontal: 300, Confidence: 68, Altitude: &altitude, Vertical: 20}
	cases := []struct {
		name      string
		supported []models.SupportedGADShapes
		vertical  bool
		want      string
	}{
		{"any, 2D", nil, false, `"shape":"POINT_UNCERTAINTY_CIRCLE"`},
		{"any, 3D", nil, true, `"shape":"POINT_ALTITUDE_UNCERTAINTY"`},
		{"ellipse only", []models.SupportedGADShapes{models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_ELLIPSE}, false, `"confidence":68`},
		{"point only", []models.SupportedGADShapes{models.SUPPORTEDGADSHAPES_POINT}, true, `{"shape":"POINT","point":{"lon":13.4,"lat":52.5}}`},
		{"3D not supported", []models.SupportedGADShapes{models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_CIRCLE}, true, `"shape":"POINT_UNCERTAINTY_CIRCLE"`},
	}
	for _, c := range cases {
		area, err := Shape(e, c.supported, c.vertical)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		raw, err := json.Marshal(area)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), c.want) {
			t.Errorf("%s: %s does not contain %s", c.name, raw, c.want)
		}
	}
	if _, err := Shape(e, []models.SupportedGADShapes{models.SUPPORTEDGADSHAPES_POLYGON}, false); err != ErrNoShape {
		t.Fatalf("polygon only: err = %v", err)
	}
}

func TestShapeRoundTripsThroughGeographicArea(t *testing.T) {
	area, err := Shape(Estimate{Latitude: -33.9, Longitude: 151.2, Horizontal: 120}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(area)
	if err != nil {
		t.Fatal(err)
	}
	var back models.GeographicArea
	if err := json.Unmarshal(raw, &back); err != nil || back.PointUncertaintyCircle == nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if Radius(back) < 120 || back.PointUncertaintyCircle.GetPoint().Lat != -33.9 {
		t.Fatalf("decoded %+v", back.PointUncertaintyCircle)
	}
}
