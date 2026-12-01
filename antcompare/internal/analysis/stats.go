package analysis

import (
	"hash/fnv"
	"math"
	"math/rand/v2"
	"sort"
)

func (a analyzer) rng(dir, key string) *rand.Rand {
	h := fnv.New64a()
	h.Write([]byte(a.o.SeedKey))
	h.Write([]byte{0})
	h.Write([]byte(dir))
	h.Write([]byte{0})
	h.Write([]byte(key))
	s := h.Sum64()
	return rand.New(rand.NewPCG(s, s^0x9e3779b97f4a7c15))
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	n := len(c)
	if n%2 == 1 {
		return c[n/2]
	}
	return (c[n/2-1] + c[n/2]) / 2
}

// stationMeans returns the sorted station names and each station's mean delta.
func stationMeans(pairs []Pair) ([]string, []float64) {
	sum := map[string]float64{}
	cnt := map[string]int{}
	for _, p := range pairs {
		sum[p.Station] += p.Delta
		cnt[p.Station]++
	}
	names := make([]string, 0, len(sum))
	for n := range sum {
		names = append(names, n)
	}
	sort.Strings(names)
	m := make([]float64, len(names))
	for i, n := range names {
		m[i] = sum[n] / float64(cnt[n])
	}
	return names, m
}

// bootstrap resamples n clusters B times. stat fills out (k values) and reports
// whether the replicate is usable. Result: k slices of usable replicates.
func bootstrap(n, B, k int, r *rand.Rand, stat func(idx []int, out []float64) bool) [][]float64 {
	reps := make([][]float64, k)
	idx := make([]int, n)
	out := make([]float64, k)
	for b := 0; b < B; b++ {
		for i := range idx {
			idx[i] = r.IntN(n)
		}
		if !stat(idx, out) {
			continue
		}
		for j := 0; j < k; j++ {
			reps[j] = append(reps[j], out[j])
		}
	}
	return reps
}

// ciP gives the 95 % percentile interval and the two-sided bootstrap p-value.
func ciP(reps []float64, fallback float64) (lo, hi, p float64) {
	n := len(reps)
	if n == 0 {
		return fallback, fallback, 1
	}
	s := append([]float64(nil), reps...)
	sort.Float64s(s)
	li := int(math.Floor(0.025 * float64(n)))
	hi_ := int(math.Ceil(0.975*float64(n))) - 1
	if li < 0 {
		li = 0
	}
	if hi_ >= n {
		hi_ = n - 1
	}
	if hi_ < li {
		hi_ = li
	}
	le, ge := 0, 0
	for _, x := range s {
		if x <= 0 {
			le++
		}
		if x >= 0 {
			ge++
		}
	}
	m := le
	if ge < m {
		m = ge
	}
	p = math.Min(1, 2*float64(m+1)/float64(n+1))
	return s[li], s[hi_], p
}

// estimate computes the station-mean estimate of B minus A for pairs.
func (a analyzer) estimate(pairs []Pair, B int, dir, key string) Estimate {
	e := Estimate{P: 1, PHolm: 1}
	if len(pairs) == 0 {
		return e
	}
	_, ms := stationMeans(pairs)
	d := make([]float64, len(pairs))
	for i, p := range pairs {
		d[i] = p.Delta
	}
	e.Stations, e.Pairs = len(ms), len(pairs)
	e.Theta, e.PairMean, e.Median = mean(ms), mean(d), median(ms)
	for _, m := range ms {
		if m > 0.5 {
			e.Better++
		} else if m < -0.5 {
			e.Worse++
		}
	}
	reps := bootstrap(len(ms), B, 1, a.rng(dir, key), func(idx []int, out []float64) bool {
		s := 0.0
		for _, i := range idx {
			s += ms[i]
		}
		out[0] = s / float64(len(idx))
		return true
	})
	e.CILo, e.CIHi, e.P = ciP(reps[0], e.Theta)
	if len(ms) < 2 {
		// One cluster: every resample is the same value, so the bootstrap says
		// nothing about the spread.
		e.CILo, e.CIHi, e.P = e.Theta, e.Theta, 1
	}
	e.PHolm = e.P
	return e
}

// twoGroup splits pairs into groups sel=+1 and sel=-1 (0 is ignored) and returns
// the sum estimate (theta1+theta2)/2 and the difference estimate
// (theta1-theta2)/2 from one shared bootstrap. ok needs MinStratumSta stations in
// each group. Median, Better and Worse are not filled.
func (a analyzer) twoGroup(pairs []Pair, sel func(Pair) int, dir, key string) (sum, diff Estimate, ok bool) {
	var g1, g2 []Pair
	for _, p := range pairs {
		switch sel(p) {
		case 1:
			g1 = append(g1, p)
		case -1:
			g2 = append(g2, p)
		}
	}
	n1, m1 := stationMeans(g1)
	n2, m2 := stationMeans(g2)
	if len(n1) < a.o.MinStratumSta || len(n2) < a.o.MinStratumSta {
		return
	}
	// stations over both groups
	idxOf := map[string]int{}
	var names []string
	for _, n := range append(append([]string{}, n1...), n2...) {
		if _, ok := idxOf[n]; !ok {
			idxOf[n] = len(names)
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for i, n := range names {
		idxOf[n] = i
	}
	v1 := make([]float64, len(names))
	v2 := make([]float64, len(names))
	h1 := make([]bool, len(names))
	h2 := make([]bool, len(names))
	for i, n := range n1 {
		v1[idxOf[n]], h1[idxOf[n]] = m1[i], true
	}
	for i, n := range n2 {
		v2[idxOf[n]], h2[idxOf[n]] = m2[i], true
	}
	thetas := func(idx []int) (t1, t2 float64, good bool) {
		var s1, s2 float64
		var c1, c2 int
		for _, i := range idx {
			if h1[i] {
				s1 += v1[i]
				c1++
			}
			if h2[i] {
				s2 += v2[i]
				c2++
			}
		}
		if c1 == 0 || c2 == 0 {
			return 0, 0, false
		}
		return s1 / float64(c1), s2 / float64(c2), true
	}
	all := make([]int, len(names))
	for i := range all {
		all[i] = i
	}
	t1, t2, _ := thetas(all)
	reps := bootstrap(len(names), a.o.Bootstrap, 2, a.rng(dir, key), func(idx []int, out []float64) bool {
		x, y, good := thetas(idx)
		out[0], out[1] = (x+y)/2, (x-y)/2
		return good
	})
	pm := (mean(pairDeltas(g1)) + mean(pairDeltas(g2))) / 2
	pd := (mean(pairDeltas(g1)) - mean(pairDeltas(g2))) / 2
	sum = Estimate{Stations: len(names), Pairs: len(g1) + len(g2), Theta: (t1 + t2) / 2, PairMean: pm}
	diff = Estimate{Stations: len(names), Pairs: len(g1) + len(g2), Theta: (t1 - t2) / 2, PairMean: pd}
	sum.CILo, sum.CIHi, sum.P = ciP(reps[0], sum.Theta)
	diff.CILo, diff.CIHi, diff.P = ciP(reps[1], diff.Theta)
	sum.PHolm, diff.PHolm = sum.P, diff.P
	return sum, diff, true
}

func pairDeltas(ps []Pair) []float64 {
	d := make([]float64, len(ps))
	for i, p := range ps {
		d[i] = p.Delta
	}
	return d
}

// verdict sets Verdict and Nominal from the estimate (PHolm must be final).
func (a analyzer) verdict(e *Estimate, minSta, minPrs int) {
	e.Nominal = false
	if e.Stations < minSta || e.Pairs < minPrs || e.Stations == 0 {
		e.Verdict = VerdictTooFew
		return
	}
	switch {
	case e.PHolm < 0.05 && math.Abs(e.Theta) >= a.o.Practical:
		if e.Theta > 0 {
			e.Verdict = VerdictBBetter
		} else {
			e.Verdict = VerdictABetter
		}
	case e.CILo > -a.o.Equivalence && e.CIHi < a.o.Equivalence:
		e.Verdict = VerdictEqual
	default:
		e.Verdict = VerdictUnclear
	}
	e.Nominal = e.P < 0.05 && e.PHolm >= 0.05
}

// holm returns Holm-Bonferroni adjusted p-values in the input order.
func holm(ps []float64) []float64 {
	m := len(ps)
	idx := make([]int, m)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return ps[idx[i]] < ps[idx[j]] })
	out := make([]float64, m)
	run := 0.0
	for r, i := range idx {
		v := math.Min(1, float64(m-r)*ps[i])
		if v < run {
			v = run
		}
		run = v
		out[i] = v
	}
	return out
}
