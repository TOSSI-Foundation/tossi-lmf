// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package cellid is the Cell ID positioning method (TS 38.305 clause 4.3.1,
// TS 23.273 clause 6.1.2): the UE is located in the coverage area of its
// serving NR cell.
package cellid

import (
	"fmt"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/gad"
)

// Locate returns the estimate for a UE served by the given NR cell.
func Locate(c *config.Config, ncgi models.Ncgi) (gad.Estimate, error) {
	cell := c.Cell(ncgi.PlmnId.Mcc, ncgi.PlmnId.Mnc, ncgi.NrCellId)
	if cell == nil {
		return gad.Estimate{}, fmt.Errorf("cell %s-%s-%s has no configured location", ncgi.PlmnId.Mcc, ncgi.PlmnId.Mnc, ncgi.NrCellId)
	}
	e := gad.Estimate{
		Latitude:   cell.Latitude,
		Longitude:  cell.Longitude,
		Horizontal: cell.Radius,
		Confidence: c.Positioning.EllipseConfidence,
	}
	if cell.Altitude != nil && cell.AltitudeUncertainty != nil {
		altitude := *cell.Altitude
		e.Altitude = &altitude
		e.Vertical = *cell.AltitudeUncertainty
	}
	return e, nil
}

// Usage is the positioning method entry of a Cell ID result (TS 29.572
// clause 6.1.6.2.15): a network based method, so the mode is conventional.
func Usage() models.PositioningMethodAndUsage {
	return models.PositioningMethodAndUsage{
		Method: models.POSITIONINGMETHOD_CELLID,
		Mode:   models.POSITIONINGMODE_CONVENTIONAL,
		Usage:  models.USAGE_SUCCESS_RESULTS_USED_TO_GENERATE_LOCATION,
	}
}
