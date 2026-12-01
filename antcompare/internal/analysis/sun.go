package analysis

import (
	"math"
	"time"
)

const d2r = math.Pi / 180

func n360(x float64) float64 {
	x = math.Mod(x, 360)
	if x < 0 {
		x += 360
	}
	return x
}

// subsolar is the point where the sun is overhead at t (low precision, about
// 0.1 degree). Port of subsolar() in logotter map-module.js.
func subsolar(t time.Time) (lat, lon float64) {
	ms := float64(t.UnixMilli())
	j2000 := float64(time.Date(2000, 1, 1, 12, 0, 0, 0, time.UTC).UnixMilli())
	d := (ms - j2000) / 864e5
	g := (357.529 + 0.98560028*d) * d2r
	q := n360(280.459 + 0.98564736*d)
	L := (q + 1.915*math.Sin(g) + 0.02*math.Sin(2*g)) * d2r
	e := (23.439 - 0.00000036*d) * d2r
	lat = math.Asin(math.Sin(e)*math.Sin(L)) / d2r
	ra := n360(math.Atan2(math.Cos(e)*math.Sin(L), math.Cos(L)) / d2r)
	eot := math.Mod(q-ra+540, 360) - 180
	ut := math.Mod(math.Mod(ms, 864e5)+864e5, 864e5) / 36e5
	lon = n360(15*(12-ut)-eot+180) - 180
	return lat, lon
}

// SunElevation is the sun's elevation in degrees at t for a position.
func SunElevation(t time.Time, lat, lon float64) float64 {
	slat, slon := subsolar(t)
	c := math.Sin(lat*d2r)*math.Sin(slat*d2r) +
		math.Cos(lat*d2r)*math.Cos(slat*d2r)*math.Cos((lon-slon)*d2r)
	z := math.Acos(math.Max(-1, math.Min(1, c))) / d2r
	return 90 - z
}

type sunState int

const (
	sunDay sunState = iota
	sunTwilight
	sunNight
)

func sunClass(elev float64) sunState {
	switch {
	case elev >= 6:
		return sunDay
	case elev <= -12:
		return sunNight
	}
	return sunTwilight
}

// ClassifyPath returns PathDay, PathNight, PathGreyline or PathMixed for a path
// between two positions at t: each end is day (sun >= +6 deg), twilight
// (-12 .. +6) or night (<= -12); both night = night, both day = day, any end in
// twilight = greyline, else mixed.
func ClassifyPath(t time.Time, lat1, lon1, lat2, lon2 float64) string {
	a := sunClass(SunElevation(t, lat1, lon1))
	b := sunClass(SunElevation(t, lat2, lon2))
	switch {
	case a == sunNight && b == sunNight:
		return PathNight
	case a == sunDay && b == sunDay:
		return PathDay
	case a == sunTwilight || b == sunTwilight:
		return PathGreyline
	}
	return PathMixed
}
