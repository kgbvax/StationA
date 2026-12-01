package analysis

import (
	"fmt"
	"math"
	"sort"
)

var sectorNames = []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}

var distKeys = []string{"lt500", "500-1500", "1500-3000", "gt3000"}
var distLabels = []string{"<500 km", "500-1500 km", "1500-3000 km", ">3000 km"}

func sectorOf(az float64) int {
	return int(math.Floor(n360(az+22.5)/45)) % 8
}

func distBand(km float64) int {
	switch {
	case km < 500:
		return 0
	case km < 1500:
		return 1
	case km < 3000:
		return 2
	}
	return 3
}

// family builds the strata of one family; Holm applies over the eligible ones.
func (a analyzer) family(dir, fname string, pairs []Pair, keys, labels []string, keyOf func(Pair) string) []Stratum {
	out := make([]Stratum, len(keys))
	var elig []int
	var ps []float64
	for i, k := range keys {
		var sub []Pair
		for _, p := range pairs {
			if p.HasLoc && keyOf(p) == k {
				sub = append(sub, p)
			}
		}
		e := a.estimate(sub, a.o.BootstrapStr, dir, fname+":"+k)
		out[i] = Stratum{Key: k, Label: labels[i], Est: e}
		if e.Stations >= a.o.MinStratumSta && e.Pairs >= a.o.MinStratumPrs {
			elig = append(elig, i)
			ps = append(ps, e.P)
		}
	}
	for j, h := range holm(ps) {
		out[elig[j]].Est.PHolm = h
	}
	for i := range out {
		a.verdict(&out[i].Est, a.o.MinStratumSta, a.o.MinStratumPrs)
	}
	return out
}

func (a analyzer) strata(dr *DirResult, pairs []Pair) {
	dir := dr.Dir
	dr.Sectors = a.family(dir, "sector", pairs, sectorNames, sectorNames,
		func(p Pair) string { return sectorNames[sectorOf(p.AzDeg)] })
	dr.Distance = a.family(dir, "distance", pairs, distKeys, distLabels,
		func(p Pair) string { return distKeys[distBand(p.DistKm)] })
	pc := []string{PathDay, PathNight, PathGreyline, PathMixed}
	dr.PathClass = a.family(dir, "path", pairs, pc, pc,
		func(p Pair) string { return p.PathClass })
	present := map[int]bool{}
	for _, p := range pairs {
		if p.HasLoc {
			present[p.Mid.UTC().Hour()] = true
		}
	}
	var hs []int
	for h := range present {
		hs = append(hs, h)
	}
	sort.Ints(hs)
	keys := make([]string, len(hs))
	for i, h := range hs {
		keys[i] = fmt.Sprintf("%02d", h)
	}
	dr.Hours = a.family(dir, "hour", pairs, keys, keys,
		func(p Pair) string { return fmt.Sprintf("%02d", p.Mid.UTC().Hour()) })
}
