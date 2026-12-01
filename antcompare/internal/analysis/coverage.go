package analysis

import (
	"math"
	"sort"
	"time"
)

const covWindow = 30 * time.Minute

// signP is the two-sided exact binomial sign test (p = 0.5) for a vs b.
func signP(a, b int) float64 {
	n := a + b
	if n == 0 {
		return 1
	}
	k := a
	if b < k {
		k = b
	}
	lg := func(x int) float64 { v, _ := math.Lgamma(float64(x) + 1); return v }
	cum := 0.0
	for i := 0; i <= k; i++ {
		cum += math.Exp(lg(n) - lg(i) - lg(n-i) - float64(n)*math.Ln2)
	}
	return math.Min(1, 2*cum)
}

func percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(q*float64(len(sorted)))) - 1
	if i < 0 {
		i = 0
	}
	return sorted[i]
}

// coverage counts distinct counterparts per antenna in 30-minute windows from
// each run's start. Slots of a block are prorated by its overlap with a window.
func (a analyzer) coverage(dir string, rds []runData) Coverage {
	cov := Coverage{Windows: []CoverageWindow{}, BestDist: []SectorDist{}}
	var slotsA, slotsB []float64
	for _, rd := range rds {
		r := rd.run
		start, end := r.Start, r.End
		for _, b := range r.Blocks {
			if start.IsZero() || b.Start.Before(start) {
				start = b.Start
			}
			if b.End.After(end) {
				end = b.End
			}
		}
		if !end.After(start) {
			continue
		}
		nw := int(math.Ceil(float64(end.Sub(start)) / float64(covWindow)))
		for w := 0; w < nw; w++ {
			ws := start.Add(time.Duration(w) * covWindow)
			we := ws.Add(covWindow)
			var sa, sb float64
			for _, b := range r.Blocks {
				bs, be := b.Start, b.End
				if bs.Before(ws) {
					bs = ws
				}
				if be.After(we) {
					be = we
				}
				if !be.After(bs) || !b.End.After(b.Start) {
					continue
				}
				n := b.RXSlots
				if dir == DirTX {
					n = b.TXSlots
				}
				f := float64(n) * float64(be.Sub(bs)) / float64(b.End.Sub(b.Start))
				if b.Side == SideA {
					sa += f
				} else if b.Side == SideB {
					sb += f
				}
			}
			da, db := map[string]bool{}, map[string]bool{}
			for _, ob := range rd.obs {
				if ob.Dir != dir || ob.Slot.Before(ws) || !ob.Slot.Before(we) {
					continue
				}
				if ob.Side == SideA {
					da[ob.Counterpart] = true
				} else if ob.Side == SideB {
					db[ob.Counterpart] = true
				}
			}
			for c := range da {
				if !db[c] {
					cov.OnlyA++
				}
			}
			for c := range db {
				if !da[c] {
					cov.OnlyB++
				}
			}
			cov.Windows = append(cov.Windows, CoverageWindow{Start: ws, DistinctA: len(da), DistinctB: len(db),
				SlotsA: int(math.Round(sa)), SlotsB: int(math.Round(sb))})
			slotsA, slotsB = append(slotsA, sa), append(slotsB, sb)
		}
	}
	cov.SignP = signP(cov.OnlyA, cov.OnlyB)
	var dA, dB, sA, sB float64
	for i, w := range cov.Windows {
		dA += float64(w.DistinctA)
		dB += float64(w.DistinctB)
		sA += slotsA[i]
		sB += slotsB[i]
	}
	if sA > 0 {
		cov.RateA = dA / sA
	}
	if sB > 0 {
		cov.RateB = dB / sB
	}
	if cov.RateA > 0 {
		cov.Ratio = cov.RateB / cov.RateA
		W := cov.Windows
		reps := bootstrap(len(W), a.o.BootstrapStr, 1, a.rng(dir, "coverage"), func(idx []int, out []float64) bool {
			var da, db, sa, sb float64
			for _, i := range idx {
				da += float64(W[i].DistinctA)
				db += float64(W[i].DistinctB)
				sa += slotsA[i]
				sb += slotsB[i]
			}
			if sa == 0 || sb == 0 || da == 0 {
				return false
			}
			out[0] = (db / sb) / (da / sa)
			return true
		})
		cov.RatioCILo, cov.RatioCIHi, _ = ciP(reps[0], cov.Ratio)
	}
	cov.BestDist = bestDist(dir, rds)
	return cov
}

func bestDist(dir string, rds []runData) []SectorDist {
	type key struct {
		side, cp string
	}
	var da, db [8][]float64
	seen := map[key]bool{}
	for _, rd := range rds {
		for _, ob := range rd.obs {
			if ob.Dir != dir || !ob.HasLoc {
				continue
			}
			k := key{ob.Side, ob.Counterpart}
			if seen[k] {
				continue
			}
			seen[k] = true
			s := sectorOf(ob.AzDeg)
			if ob.Side == SideA {
				da[s] = append(da[s], ob.DistKm)
			} else if ob.Side == SideB {
				db[s] = append(db[s], ob.DistKm)
			}
		}
	}
	out := make([]SectorDist, 8)
	for s := range out {
		sort.Float64s(da[s])
		sort.Float64s(db[s])
		sd := SectorDist{Sector: sectorNames[s], CountA: len(da[s]), CountB: len(db[s])}
		if n := len(da[s]); n > 0 {
			sd.MaxA, sd.P90A = da[s][n-1], percentile(da[s], 0.9)
		}
		if n := len(db[s]); n > 0 {
			sd.MaxB, sd.P90B = db[s][n-1], percentile(db[s], 0.9)
		}
		out[s] = sd
	}
	return out
}
