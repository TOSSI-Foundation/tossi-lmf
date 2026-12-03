// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package ecid

import (
	"errors"
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrppa"
)

const cfgYAML = `
nrfUri: http://nrf:8081
sbi: {registerAddress: 127.0.0.1}
plmnList: [{mcc: "001", mnc: "01"}]
positioning: {ecid: {pathLossExponent: 3.5, pathLossAt1mDb: 43.3, shadowingDb: 6}}
cells:
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "000066c00", latitude: 52.52, longitude: 13.405, radius: 800, pci: 1, arfcn: 368500, ssbPowerDbm: 18}
  - {plmn: {mcc: "001", mnc: "01"}, nrCellId: "000066c01", latitude: 52.53, longitude: 13.405, radius: 800, pci: 2, arfcn: 368500}
`

func cfg(t *testing.T) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(cfgYAML))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func serving(t *testing.T, cellID uint64) nrppa.CGI {
	t.Helper()
	p, err := nrppa.NewPLMN("001", "01")
	if err != nil {
		t.Fatal(err)
	}
	return nrppa.CGI{PLMN: p, CellID: cellID}
}

func ssRSRP(cells ...nrppa.CellMeasurement) nrppa.MeasuredResult {
	return nrppa.MeasuredResult{Quantity: nrppa.QuantitySSRSRP, Cells: cells}
}

func value(v int) *int { return &v }

// TS 38.133 table 10.1.6.1-1: 1 dB steps, value 1 is -156 to -155 dBm.
func TestReportValueMapping(t *testing.T) {
	for _, c := range []struct {
		v    int
		want float64
		ok   bool
	}{{0, -156.5, true}, {1, -155.5, true}, {60, -96.5, true}, {125, -31.5, true}, {126, -30.5, true}, {127, 0, false}} {
		if got, ok := SSRSRPdBm(c.v); got != c.want || ok != c.ok {
			t.Errorf("SS-RSRP %d = %v %v", c.v, got, ok)
		}
	}
	if got, _ := EUTRARSRPdBm(1); got != -139.5 {
		t.Errorf("E-UTRA RSRP 1 = %v", got)
	}
}

func TestServingCellOnly(t *testing.T) {
	e, technique, err := Estimate(cfg(t), &nrppa.ECIDResult{ServingCell: serving(t, 0x000066C01)})
	if err != nil || technique != ServingCell || e.Latitude != 52.53 || e.Horizontal != 800 || e.Arc != nil {
		t.Fatalf("%+v %s %v", e, technique, err)
	}
	if _, _, err := Estimate(cfg(t), &nrppa.ECIDResult{ServingCell: serving(t, 0x123)}); !errors.Is(err, ErrUnknownCell) {
		t.Fatalf("unknown cell: %v", err)
	}
}

// The gNB antenna position replaces the configured one.
func TestAccessPointPosition(t *testing.T) {
	ap := &nrppa.AccessPointPosition{Latitude: 4900000, Longitude: 609000}
	e, _, err := Estimate(cfg(t), &nrppa.ECIDResult{ServingCell: serving(t, 0x000066C01), AccessPoint: ap})
	if err != nil || math.Abs(e.Latitude-52.5714) > 1e-3 || math.Abs(e.Longitude-13.0678) > 1e-3 {
		t.Fatalf("%+v %v", e, err)
	}
}

// One serving cell RSRP and the SSB power give a distance band.
func TestRSRPRanging(t *testing.T) {
	// RSRP -96.5 dBm, SSB power 18 dBm: path loss 114.5 dB, so
	// d = 10^((114.5 - 43.3) / 35) = 108 m, band 10^(+-6/35) = x0.67..x1.48.
	res := &nrppa.ECIDResult{ServingCell: serving(t, 0x000066C00), Measured: []nrppa.MeasuredResult{
		ssRSRP(nrppa.CellMeasurement{PCI: 1, ARFCN: 368500, Value: value(60)}),
	}}
	e, technique, err := Estimate(cfg(t), res)
	if err != nil || technique != RSRPRanging || e.Arc == nil {
		t.Fatalf("%+v %s %v", e, technique, err)
	}
	d := math.Pow(10, (114.5-43.3)/35)
	if math.Abs(e.Arc.InnerRadius-d*math.Pow(10, -6.0/35)) > 0.01 || math.Abs(e.Arc.OuterRadius-d*math.Pow(10, 6.0/35)) > 0.01 ||
		e.Horizontal != e.Arc.OuterRadius || e.Confidence != 68 || e.Latitude != 52.52 {
		t.Fatalf("arc %+v (d %.1f) estimate %+v", e.Arc, d, e)
	}
	// A stronger CSI-RSRP does not replace the SS-RSRP used for ranging.
	res.Measured = append(res.Measured, nrppa.MeasuredResult{Quantity: nrppa.QuantityCSIRSRP, Cells: []nrppa.CellMeasurement{
		{PCI: 1, ARFCN: 368500, Value: value(90)},
	}})
	if again, _, err := Estimate(cfg(t), res); err != nil || again.Arc == nil || again.Arc.InnerRadius != e.Arc.InnerRadius {
		t.Fatalf("with CSI-RSRP: %+v %v", again.Arc, err)
	}
	// Only a CSI-RSRP: no ranging.
	only := &nrppa.ECIDResult{ServingCell: res.ServingCell, Measured: res.Measured[1:]}
	if _, technique, err := Estimate(cfg(t), only); err != nil || technique != ServingCell {
		t.Fatalf("CSI only: %s %v", technique, err)
	}
	res.Measured = res.Measured[:1]
	// A path loss putting the UE beyond the cell gives no band.
	res.Measured[0].Cells[0].Value = value(5)
	if _, technique, err := Estimate(cfg(t), res); err != nil || technique != ServingCell {
		t.Fatalf("far RSRP: %s %v", technique, err)
	}
}

// Two cells with equal RSRP put the UE halfway between their sites; the
// neighbour is found by PCI and ARFCN.
func TestWeightedCentroid(t *testing.T) {
	res := &nrppa.ECIDResult{ServingCell: serving(t, 0x000066C00), Measured: []nrppa.MeasuredResult{
		ssRSRP(nrppa.CellMeasurement{PCI: 1, ARFCN: 368500, Value: value(60)}, nrppa.CellMeasurement{PCI: 2, ARFCN: 368500, Value: value(60)}),
		ssRSRP(nrppa.CellMeasurement{PCI: 9, ARFCN: 1, Value: value(90)}), // unknown cell, ignored
	}}
	e, technique, err := Estimate(cfg(t), res)
	if err != nil || technique != WeightedCentroid {
		t.Fatalf("%s %v", technique, err)
	}
	if math.Abs(e.Latitude-52.525) > 1e-6 || math.Abs(e.Longitude-13.405) > 1e-9 {
		t.Fatalf("centroid %f %f", e.Latitude, e.Longitude)
	}
	// Sites 1.11 km apart: 556 m from the centroid each, capped at 800 m.
	if math.Abs(e.Horizontal-556) > 2 || e.Arc != nil {
		t.Fatalf("uncertainty %f", e.Horizontal)
	}
	// 10 dB more on the serving cell pulls the estimate towards it.
	res.Measured[0].Cells[0].Value = value(70)
	if e, _, err = Estimate(cfg(t), res); err != nil {
		t.Fatal(err)
	}
	if e.Latitude >= 52.525 || e.Latitude <= 52.52 {
		t.Fatalf("weighted centroid %f", e.Latitude)
	}
}
