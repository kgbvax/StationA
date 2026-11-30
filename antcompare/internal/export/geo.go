package export

import (
	"math"
	"strings"
)

// LocatorLatLon converts a 4- or 6+-character Maidenhead locator to the centre of
// its square or subsquare, matching HB9HIT's mhToLatLon. ok is false on bad input.
func LocatorLatLon(loc string) (lat, lon float64, ok bool) {
	s := strings.ToUpper(strings.TrimSpace(loc))
	if len(s) < 4 || s[0] < 'A' || s[0] > 'R' || s[1] < 'A' || s[1] > 'R' ||
		s[2] < '0' || s[2] > '9' || s[3] < '0' || s[3] > '9' {
		return 0, 0, false
	}
	lon = float64(s[0]-'A')*20 - 180 + float64(s[2]-'0')*2
	lat = float64(s[1]-'A')*10 - 90 + float64(s[3]-'0')
	if len(s) >= 6 && s[4] >= 'A' && s[4] <= 'X' && s[5] >= 'A' && s[5] <= 'X' {
		return lat + float64(s[5]-'A')/24 + 1.0/48, lon + float64(s[4]-'A')/12 + 1.0/24, true
	}
	return lat + 0.5, lon + 1, true
}

const earthRadiusKm = 6371.0

// DistAz is the great-circle distance (km) and initial bearing (deg, 0..360) from a to b.
func DistAz(lat1, lon1, lat2, lon2 float64) (km, az float64) {
	r := math.Pi / 180
	p1, p2 := lat1*r, lat2*r
	dp, dl := (lat2-lat1)*r, (lon2-lon1)*r
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	km = 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(h)))
	y := math.Sin(dl) * math.Cos(p2)
	x := math.Cos(p1)*math.Sin(p2) - math.Sin(p1)*math.Cos(p2)*math.Cos(dl)
	az = math.Mod(math.Atan2(y, x)/r+360, 360)
	return km, az
}
