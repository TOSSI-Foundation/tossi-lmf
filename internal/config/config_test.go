// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"strings"
	"testing"
)

func TestSampleConfigLoads(t *testing.T) {
	c, err := Load("../../config/lmfcfg.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if c.LmfID != "tossi-lmf-1" || c.ApiRoot() != "http://lmf:8000" || c.ListenAddress() != "0.0.0.0:8000" {
		t.Fatalf("lmfId %q apiRoot %q listen %q", c.LmfID, c.ApiRoot(), c.ListenAddress())
	}
	cell := c.Cell("001", "01", "00066C000")
	if cell == nil || cell.Radius != 300 || c.CellByPCI(1, 368500) != cell || c.CellByPCIOnly(1) != cell || c.CellByPCIOnly(2) != nil {
		t.Fatalf("cell lookup = %+v", cell)
	}
}

func TestDefaultsAndGeneratedInstanceID(t *testing.T) {
	c, err := Parse([]byte(`
nrfUri: http://nrf:8081
sbi: {registerAddress: 10.0.0.5}
plmnList: [{mcc: "001", mnc: "01"}]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.NfInstanceID) != 36 || c.LmfID != c.NfInstanceID {
		t.Fatalf("nfInstanceId %q lmfId %q", c.NfInstanceID, c.LmfID)
	}
	if c.HeartbeatSeconds != DefaultHeartbeatSeconds || c.Sbi.Port != DefaultPort || c.Sbi.Scheme != "http" ||
		c.Positioning.EllipseConfidence != DefaultEllipseConfidence || c.MaxResponseTime().Seconds() != DefaultMaxResponseSeconds {
		t.Fatalf("defaults not applied: %+v", c)
	}
	u := c.Positioning.Uplink
	if u.Enabled || u.MinTRPs != DefaultMinTRPs || u.Activation != ActivationNone || u.TimeoutSeconds != DefaultUplinkTimeout ||
		u.TimingSigma != DefaultTimingSigma || u.Samples != 1 || u.UEAltitude != nil || u.AngleSigma != DefaultAngleSigma || u.TRPRefreshSeconds != DefaultTRPRefreshSeconds {
		t.Fatalf("uplink defaults not applied: %+v", u)
	}
}

func TestInvalidConfigsAreRejected(t *testing.T) {
	base := "nrfUri: http://nrf:8081\nsbi: {registerAddress: lmf}\nplmnList: [{mcc: \"001\", mnc: \"01\"}]\n"
	cases := map[string]string{
		"not a UUID":     "nfInstanceId: lmf-1\n" + base,
		"not an http":    "nrfUri: nrf:8081\nsbi: {registerAddress: lmf}\nplmnList: [{mcc: \"001\", mnc: \"01\"}]\n",
		"plmnList":       "nrfUri: http://nrf:8081\nsbi: {registerAddress: lmf}\n",
		"MCC and MNC":    "nrfUri: http://nrf:8081\nsbi: {registerAddress: lmf}\nplmnList: [{mcc: \"1\", mnc: \"01\"}]\n",
		"registerAddr":   "nrfUri: http://nrf:8081\nplmnList: [{mcc: \"001\", mnc: \"01\"}]\n",
		"tls":            "nrfUri: http://nrf:8081\nsbi: {registerAddress: lmf, scheme: https}\nplmnList: [{mcc: \"001\", mnc: \"01\"}]\n",
		"9 hex digits":   base + "cells: [{plmn: {mcc: \"001\", mnc: \"01\"}, nrCellId: \"66c00\", latitude: 1, longitude: 1, radius: 10}]\n",
		"out of range":   base + "cells: [{plmn: {mcc: \"001\", mnc: \"01\"}, nrCellId: \"000066c00\", latitude: 91, longitude: 1, radius: 10}]\n",
		"radius":         base + "cells: [{plmn: {mcc: \"001\", mnc: \"01\"}, nrCellId: \"000066c00\", latitude: 1, longitude: 1}]\n",
		"listed twice":   base + "cells: [{plmn: {mcc: \"001\", mnc: \"01\"}, nrCellId: \"000066c00\", latitude: 1, longitude: 1, radius: 5}, {plmn: {mcc: \"001\", mnc: \"01\"}, nrCellId: \"000066C00\", latitude: 1, longitude: 1, radius: 5}]\n",
		"field unknown":  base + "unknownKey: 1\n",
		"is not 0..5":    base + "positioning: {uplink: {granularity: 6}}\n",
		"semipersistent": base + "positioning: {uplink: {activation: always}}\n",
		"Id 16 is not":   base + "positioning: {uplink: {srsResourceSetId: 16}}\n",
		"samples 21":     base + "positioning: {uplink: {samples: 21}}\n",
		"must not be ne": base + "cells: [{plmn: {mcc: \"001\", mnc: \"01\"}, nrCellId: \"000066c00\", latitude: 1, longitude: 1, radius: 5, altitudeUncertainty: -1}]\n",
	}
	for want, raw := range cases {
		_, err := Parse([]byte(raw))
		if err == nil {
			t.Errorf("%s: accepted", want)
			continue
		}
		if want != "field unknown" && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %q", want, err)
		}
	}
}
