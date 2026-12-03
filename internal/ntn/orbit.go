// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package ntn locates a UE served by a satellite from round trips measured
// at different instants of the satellite's pass (TS 38.305 clause 8.10.1,
// network verification of UE location in NTN): the satellite position at
// each instant comes from its ephemeris, which the LMF gets from OAM (TS
// 38.305 clause 5.4), and the UE is solved on the Earth's surface.
package ntn

import (
	"errors"
	"math"
	"time"
)

// Physical constants (WGS 84).
const (
	// Mu is the Earth's gravitational parameter in m^3/s^2.
	Mu = 3.986004418e14
	// OmegaEarth is the Earth's rotation rate in rad/s.
	OmegaEarth = 7.2921150e-5
	// SpeedOfLight in m/s.
	SpeedOfLight = 299792458.0
	semiMajor    = 6378137.0
	flattening   = 1 / 298.257223563
)

var eccSquared = flattening * (2 - flattening)

// Vec3 is a vector in metres or metres per second.
type Vec3 [3]float64

func (a Vec3) Add(b Vec3) Vec3      { return Vec3{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func (a Vec3) Sub(b Vec3) Vec3      { return Vec3{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func (a Vec3) Scale(s float64) Vec3 { return Vec3{a[0] * s, a[1] * s, a[2] * s} }
func (a Vec3) Dot(b Vec3) float64   { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func (a Vec3) Norm() float64        { return math.Sqrt(a.Dot(a)) }
func (a Vec3) Cross(b Vec3) Vec3 {
	return Vec3{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

// Orbit is a satellite ephemeris as TS 38.331 positionVelocity-r17 gives
// it: the position and velocity in the Earth-fixed frame (ECEF) at an
// epoch. The satellite follows a two-body (Keplerian) orbit.
type Orbit struct {
	Epoch    time.Time
	Position Vec3 // ECEF, m
	Velocity Vec3 // ECEF, m/s
}

// ErrOrbit means the ephemeris does not describe a bound orbit.
var ErrOrbit = errors.New("ntn: ephemeris is not a bound orbit")

// At returns the ECEF position of the satellite at t. The state is moved to
// the inertial frame that coincides with ECEF at the epoch, propagated with
// the universal variable formulation of the two-body problem, and rotated
// back by the Earth's rotation since the epoch.
func (o Orbit) At(t time.Time) (Vec3, error) {
	dt := t.Sub(o.Epoch).Seconds()
	omega := Vec3{0, 0, OmegaEarth}
	r0 := o.Position
	v0 := o.Velocity.Add(omega.Cross(r0))
	r, err := kepler(r0, v0, dt)
	if err != nil {
		return Vec3{}, err
	}
	return rotateZ(r, -OmegaEarth*dt), nil
}

func rotateZ(v Vec3, angle float64) Vec3 {
	c, s := math.Cos(angle), math.Sin(angle)
	return Vec3{c*v[0] - s*v[1], s*v[0] + c*v[1], v[2]}
}

// stumpff returns the Stumpff functions C(z) and S(z).
func stumpff(z float64) (c, s float64) {
	switch {
	case z > 1e-8:
		sz := math.Sqrt(z)
		return (1 - math.Cos(sz)) / z, (sz - math.Sin(sz)) / (sz * sz * sz)
	case z < -1e-8:
		sz := math.Sqrt(-z)
		return (math.Cosh(sz) - 1) / -z, (math.Sinh(sz) - sz) / (sz * sz * sz)
	}
	return 0.5 - z/24, 1.0/6 - z/120
}

// kepler propagates an inertial state by dt seconds: Newton iteration on
// the universal anomaly, then the Lagrange f and g coefficients.
func kepler(r0, v0 Vec3, dt float64) (Vec3, error) {
	if dt == 0 {
		return r0, nil
	}
	rn := r0.Norm()
	vr := r0.Dot(v0) / rn
	alpha := 2/rn - v0.Dot(v0)/Mu // 1 / semi-major axis
	if alpha <= 0 || rn == 0 {
		return Vec3{}, ErrOrbit
	}
	sqmu := math.Sqrt(Mu)
	x := sqmu * math.Abs(alpha) * dt
	for range 50 {
		z := alpha * x * x
		c, s := stumpff(z)
		f := rn*vr/sqmu*x*x*c + (1-alpha*rn)*x*x*x*s + rn*x - sqmu*dt
		df := rn*vr/sqmu*x*(1-z*s) + (1-alpha*rn)*x*x*c + rn
		step := f / df
		x -= step
		if math.Abs(step) < 1e-9 {
			break
		}
	}
	z := alpha * x * x
	c, s := stumpff(z)
	f := 1 - x*x/rn*c
	g := dt - x*x*x/sqmu*s
	return r0.Scale(f).Add(v0.Scale(g)), nil
}

// Geodetic converts latitude and longitude in degrees and height above the
// WGS 84 ellipsoid in metres to ECEF.
func Geodetic(lat, lon, h float64) Vec3 {
	phi, lam := lat*math.Pi/180, lon*math.Pi/180
	sp, cp := math.Sin(phi), math.Cos(phi)
	n := semiMajor / math.Sqrt(1-eccSquared*sp*sp)
	return Vec3{(n + h) * cp * math.Cos(lam), (n + h) * cp * math.Sin(lam), (n*(1-eccSquared) + h) * sp}
}

// ToGeodetic converts ECEF to latitude and longitude in degrees and height
// in metres (Bowring's iteration).
func ToGeodetic(p Vec3) (lat, lon, h float64) {
	lon = math.Atan2(p[1], p[0]) * 180 / math.Pi
	rho := math.Hypot(p[0], p[1])
	phi := math.Atan2(p[2], rho*(1-eccSquared))
	for range 10 {
		sp := math.Sin(phi)
		n := semiMajor / math.Sqrt(1-eccSquared*sp*sp)
		h = rho/math.Cos(phi) - n
		if math.Abs(math.Cos(phi)) < 1e-12 {
			h = math.Abs(p[2]) - n*(1-eccSquared)
		}
		next := math.Atan2(p[2], rho*(1-eccSquared*n/(n+h)))
		if math.Abs(next-phi) < 1e-14 {
			phi = next
			break
		}
		phi = next
	}
	return phi * 180 / math.Pi, lon, h
}

// enu returns the local east and north unit vectors at a latitude and
// longitude in degrees.
func enu(lat, lon float64) (east, north Vec3) {
	phi, lam := lat*math.Pi/180, lon*math.Pi/180
	east = Vec3{-math.Sin(lam), math.Cos(lam), 0}
	north = Vec3{-math.Sin(phi) * math.Cos(lam), -math.Sin(phi) * math.Sin(lam), math.Cos(phi)}
	return east, north
}
