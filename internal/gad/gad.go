// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package gad builds geographical area descriptions (TS 23.032) in the JSON
// form of TS 29.572 clause 6.1.6.2.
package gad

import (
	"errors"
	"math"
	"slices"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
)

// Estimate is a position with its uncertainty, before it is put in a shape.
type Estimate struct {
	Latitude, Longitude float64 // degrees, WGS 84
	// Horizontal is the radius of the horizontal uncertainty in metres.
	// Zero means no uncertainty is known.
	Horizontal float64
	// Confidence in percent that the UE is inside the horizontal (and,
	// for 3D shapes, vertical) uncertainty. Zero means not known.
	Confidence int32
	// Altitude in metres, with Vertical as its uncertainty. Nil when unknown.
	Altitude *float64
	Vertical float64
	// Arc, when set, describes the estimate as a ring sector around the
	// point (TS 23.032 clause 5.7), e.g. a distance band from an antenna.
	// Horizontal must then be the outer radius, used when the consumer does
	// not support arcs.
	Arc *Arc
}

// Arc is an ellipsoid arc around the estimate point.
type Arc struct {
	InnerRadius, OuterRadius float64 // metres
	OffsetAngle              float64 // degrees clockwise from north
	IncludedAngle            float64 // degrees, 360 for a full ring
}

// ErrNoShape is returned when none of the shapes the consumer supports can
// carry the estimate.
var ErrNoShape = errors.New("no supported GAD shape can describe the estimate")

// Uncertainty codes of TS 23.032 clauses 6.2 and 6.4: r = C((1+x)^K - 1).
const (
	horizontalC = 10.0
	horizontalX = 0.1
	verticalC   = 45.0
	verticalX   = 0.025
	maxK        = 127
)

// QuantizeHorizontal rounds an uncertainty radius up to the next value that
// the uncertainty code of TS 23.032 clause 6.2 can carry, so a shape never
// claims more accuracy than was measured.
func QuantizeHorizontal(r float64) float64 { return quantize(r, horizontalC, horizontalX) }

// QuantizeVertical does the same for the altitude uncertainty (clause 6.4).
func QuantizeVertical(r float64) float64 { return quantize(r, verticalC, verticalX) }

func quantize(r, c, x float64) float64 {
	if r <= 0 {
		return 0
	}
	k := math.Ceil(math.Log(r/c+1) / math.Log(1+x))
	// A value already on a code (within the millimetre rounding below) keeps
	// that code instead of moving one step up.
	if k > 0 && c*(math.Pow(1+x, k-1)-1) >= r-0.0005 {
		k--
	}
	k = math.Min(k, maxK)
	v := c * (math.Pow(1+x, k) - 1)
	return math.Round(v*1000) / 1000
}

// Shape puts the estimate in the most descriptive shape the consumer
// supports. supported lists the consumer shapes (InputData
// supportedGADShapes); when empty, every shape is taken as supported.
// wantVertical asks for altitude when the estimate has one.
func Shape(e Estimate, supported []models.SupportedGADShapes, wantVertical bool) (models.GeographicArea, error) {
	can := func(s models.SupportedGADShapes) bool { return len(supported) == 0 || slices.Contains(supported, s) }
	point := &models.GeographicalCoordinates{Lat: e.Latitude, Lon: e.Longitude}
	horizontal := float32(QuantizeHorizontal(e.Horizontal))

	if wantVertical && e.Altitude != nil {
		altitude := clampAltitude(*e.Altitude)
		if e.Horizontal > 0 && can(models.SUPPORTEDGADSHAPES_POINT_ALTITUDE_UNCERTAINTY) {
			shape := models.NewPointAltitudeUncertainty(models.SUPPORTEDGADSHAPES_POINT_ALTITUDE_UNCERTAINTY)
			shape.Point = point
			shape.Altitude = &altitude
			shape.UncertaintyEllipse = &models.UncertaintyEllipse{SemiMajor: horizontal, SemiMinor: horizontal}
			vertical := float32(QuantizeVertical(e.Vertical))
			shape.UncertaintyAltitude = &vertical
			confidence := e.Confidence
			shape.Confidence = &confidence
			if confidence > 0 {
				shape.VConfidence = &confidence
			}
			return models.GeographicArea{PointAltitudeUncertainty: shape}, nil
		}
		if e.Horizontal == 0 && can(models.SUPPORTEDGADSHAPES_POINT_ALTITUDE) {
			shape := models.NewPointAltitude(models.SUPPORTEDGADSHAPES_POINT_ALTITUDE)
			shape.Point = point
			shape.Altitude = &altitude
			return models.GeographicArea{PointAltitude: shape}, nil
		}
	}
	if e.Arc != nil && can(models.SUPPORTEDGADSHAPES_ELLIPSOID_ARC) {
		return models.GeographicArea{EllipsoidArc: arcShape(point, *e.Arc, e.Confidence)}, nil
	}
	if e.Horizontal > 0 {
		if can(models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_CIRCLE) {
			shape := models.NewPointUncertaintyCircle(models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_CIRCLE)
			shape.Point = point
			shape.Uncertainty = &horizontal
			return models.GeographicArea{PointUncertaintyCircle: shape}, nil
		}
		if can(models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_ELLIPSE) {
			shape := models.NewPointUncertaintyEllipse(models.SUPPORTEDGADSHAPES_POINT_UNCERTAINTY_ELLIPSE)
			shape.Point = point
			shape.UncertaintyEllipse = &models.UncertaintyEllipse{SemiMajor: horizontal, SemiMinor: horizontal}
			confidence := e.Confidence
			shape.Confidence = &confidence
			return models.GeographicArea{PointUncertaintyEllipse: shape}, nil
		}
	}
	if can(models.SUPPORTEDGADSHAPES_POINT) {
		return models.GeographicArea{Point: models.NewPoint(*point, models.SUPPORTEDGADSHAPES_POINT)}, nil
	}
	return models.GeographicArea{}, ErrNoShape
}

// arcShape codes an arc as TS 23.032 clause 7.3.7 can carry it, never
// shrinking the area: the inner radius is rounded down to 5 m steps, the
// uncertainty radius (ring width) up to an uncertainty code, the offset angle
// down and the included angle up to 2 degree steps.
func arcShape(point *models.GeographicalCoordinates, a Arc, confidence int32) *models.EllipsoidArc {
	inner := int32(math.Min(math.Floor(math.Max(a.InnerRadius, 0)/5)*5, 327675))
	width := float32(QuantizeHorizontal(a.OuterRadius - float64(inner)))
	offset := int32(math.Floor(math.Mod(math.Mod(a.OffsetAngle, 360)+360, 360)/2) * 2)
	included := int32(math.Min(math.Max(math.Ceil(a.IncludedAngle/2)*2, 2), 360))
	shape := models.NewEllipsoidArc(models.SUPPORTEDGADSHAPES_ELLIPSOID_ARC)
	shape.Point = point
	shape.InnerRadius = &inner
	shape.UncertaintyRadius = &width
	shape.OffsetAngle = &offset
	shape.IncludedAngle = &included
	shape.Confidence = &confidence
	return shape
}

// clampAltitude keeps the altitude in the range of TS 29.572 Altitude
// (-32767 to 32767 metres).
func clampAltitude(a float64) float64 { return math.Max(-32767, math.Min(32767, a)) }

// Radius returns the horizontal uncertainty radius carried by a shape, or
// -1 when the shape carries none.
func Radius(area models.GeographicArea) float64 {
	switch {
	case area.PointUncertaintyCircle != nil:
		return float64(area.PointUncertaintyCircle.GetUncertainty())
	case area.PointUncertaintyEllipse != nil:
		return float64(area.PointUncertaintyEllipse.GetUncertaintyEllipse().SemiMajor)
	case area.PointAltitudeUncertainty != nil:
		return float64(area.PointAltitudeUncertainty.GetUncertaintyEllipse().SemiMajor)
	case area.EllipsoidArc != nil:
		// The farthest point of the arc from its origin.
		return float64(area.EllipsoidArc.GetInnerRadius()) + float64(area.EllipsoidArc.GetUncertaintyRadius())
	}
	return -1
}
