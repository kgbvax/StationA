package analysis

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Path classes from the sun elevation at both ends of a path.
const (
	PathDay      = "day"
	PathNight    = "night"
	PathGreyline = "greyline"
	PathMixed    = "mixed"
)

// withDefaults fills the zero values of o. runs supplies the default seed key.
func (o Options) withDefaults(runs []Run) Options {
	if o.Bootstrap <= 0 {
		o.Bootstrap = 2000
	}
	if o.BootstrapStr <= 0 {
		o.BootstrapStr = 1000
	}
	if o.MaxGapTX <= 0 {
		o.MaxGapTX = 3
	}
	if o.MaxGapTXTime <= 0 {
		o.MaxGapTXTime = 6 * time.Minute
	}
	if o.MaxGapRX <= 0 {
		o.MaxGapRX = 1
	}
	if o.MinStations <= 0 {
		o.MinStations = 15
	}
	if o.MinStratumSta <= 0 {
		o.MinStratumSta = 8
	}
	if o.MinStratumPrs <= 0 {
		o.MinStratumPrs = 12
	}
	if o.Practical <= 0 {
		o.Practical = 0.5
	}
	if o.Equivalence <= 0 {
		o.Equivalence = 1.0
	}
	if o.StrongSNR == 0 {
		o.StrongSNR = -20
	}
	if o.SeedKey == "" {
		ids := make([]string, len(runs))
		for i, r := range runs {
			ids[i] = r.ID
		}
		o.SeedKey = strings.Join(ids, ",")
	}
	if math.IsNaN(o.DipoleWireAz) || math.IsInf(o.DipoleWireAz, 0) {
		o.DipoleWireAz = 0
		o.HasWire = false
	}
	return o
}

type analyzer struct{ o Options }

// Analyze compares side B against side A over all runs. Pairs never cross runs;
// bootstrap clusters are counterpart callsigns across runs.
func Analyze(runs []Run, o Options) Result {
	o = o.withDefaults(runs)
	a := analyzer{o: o}
	res := Result{
		Runs:       []RunSummary{},
		Blocks:     []BlockPoint{},
		OffsetHist: map[string]map[int]int{DirTX: {}, DirRX: {}},
		Dropped:    map[string]map[string]int{},
		Options:    o,
	}
	if len(runs) == 0 {
		res.TX = a.analyzeDir(DirTX, nil)
		res.RX = a.analyzeDir(DirRX, nil)
		return res
	}
	rds := make([]runData, len(runs))
	for i, r := range runs {
		rds[i] = buildRun(r, o)
	}
	res.Band, res.A, res.B = runs[0].Band, runs[0].A, runs[0].B
	res.Start, res.End = runs[0].Start, runs[0].End
	for i, r := range runs {
		if r.Start.Before(res.Start) {
			res.Start = r.Start
		}
		if r.End.After(res.End) {
			res.End = r.End
		}
		for dir, m := range r.Dropped {
			if res.Dropped[dir] == nil {
				res.Dropped[dir] = map[string]int{}
			}
			for reason, n := range m {
				res.Dropped[dir][reason] += n
			}
		}
		for _, n := range r.Notes {
			if len(runs) > 1 {
				n = r.ID + ": " + n
			}
			res.Notes = append(res.Notes, n)
		}
		res.RXSource = mergeSource(res.RXSource, r.RXSource, i == 0)
		res.RXDecodes += r.RXDecodes
		for _, ob := range rds[i].obs {
			if ob.Source == SourceDecode {
				continue // no report time stamp
			}
			s := int(math.Floor(ob.Offset))
			if s < -2 {
				s = -2
			}
			if s > 20 {
				s = 20
			}
			if res.OffsetHist[ob.Dir] == nil {
				res.OffsetHist[ob.Dir] = map[int]int{}
			}
			res.OffsetHist[ob.Dir][s]++
		}
	}
	res.TX = a.analyzeDir(DirTX, rds)
	res.RX = a.analyzeDir(DirRX, rds)
	for _, rd := range rds {
		res.Runs = append(res.Runs, a.runSummary(rd))
		res.Blocks = append(res.Blocks, blockPoints(rd)...)
	}
	return res
}

func (a analyzer) runSummary(rd runData) RunSummary {
	rs := RunSummary{ID: rd.run.ID, Start: rd.run.Start}
	var tx, rx []Pair
	pos, neg := 0, 0
	for _, ip := range rd.pairs {
		if ip.Dir == DirTX {
			tx = append(tx, ip.Pair)
			switch ip.X {
			case 1:
				pos++
			case -1:
				neg++
			}
		} else {
			rx = append(rx, ip.Pair)
		}
	}
	switch {
	case pos > 0 && neg == 0:
		rs.Mapping = 1
	case neg > 0 && pos == 0:
		rs.Mapping = -1
	}
	rs.TX = a.estimate(tx, a.o.BootstrapStr, DirTX, "run:"+rd.run.ID)
	a.verdict(&rs.TX, a.o.MinStations, 0)
	rs.RX = a.estimate(rx, a.o.BootstrapStr, DirRX, "run:"+rd.run.ID)
	a.verdict(&rs.RX, a.o.MinStations, 0)
	return rs
}

func (a analyzer) analyzeDir(dir string, rds []runData) DirResult {
	o := a.o
	dr := DirResult{
		Dir:      dir,
		Reports:  map[string]int{SideA: 0, SideB: 0},
		GapHist:  map[int]int{},
		Pairs:    []Pair{},
		Stations: []StationPoint{},
	}
	var callB bool
	control := len(rds) > 0
	for _, rd := range rds {
		if rd.run.CallB != "" {
			callB = true
		}
		if rd.run.Control != "calls" {
			control = false
		}
		for _, ob := range rd.obs {
			if ob.Dir == dir {
				dr.Reports[ob.Side]++
			}
		}
		for _, ip := range rd.pairs {
			if ip.Dir == dir {
				dr.Pairs = append(dr.Pairs, ip.Pair)
				dr.GapHist[ip.Gap]++
			}
		}
	}
	pairs := dr.Pairs
	dr.Overall = a.estimate(pairs, o.Bootstrap, dir, "overall")
	a.verdict(&dr.Overall, o.MinStations, 0)

	// antenna and call effect
	xsel := func(p Pair) int { return p.X }
	if al, ga, ok := a.twoGroup(pairs, xsel, dir, "alpha"); ok {
		a.verdict(&al, o.MinStations, 0)
		a.verdict(&ga, o.MinStations, 0)
		dr.Alpha, dr.Gamma = &al, &ga
	} else if dir == DirTX && callB {
		dr.CallMixed = len(pairs) > 0 && !control
	}
	dr.Control = control
	// order-balanced, gap-1 pairs
	var g1 []Pair
	for _, p := range pairs {
		if p.Gap == 1 {
			g1 = append(g1, p)
		}
	}
	osel := func(p Pair) int {
		if p.AFirst {
			return 1
		}
		return -1
	}
	if bal, _, ok := a.twoGroup(g1, osel, dir, "balanced"); ok {
		a.verdict(&bal, o.MinStratumSta, o.MinStratumPrs)
		dr.Balanced = &bal
		dr.DriftFlag = math.Abs(bal.Theta-dr.Overall.Theta) > (dr.Overall.CIHi-dr.Overall.CILo)/2
	}
	// strong-signal sensitivity
	var strong []Pair
	for _, p := range pairs {
		if p.YA >= float64(o.StrongSNR) && p.YB >= float64(o.StrongSNR) {
			strong = append(strong, p)
		}
	}
	if len(strong) > 0 {
		e := a.estimate(strong, o.Bootstrap, dir, "strong")
		a.verdict(&e, o.MinStratumSta, o.MinStratumPrs)
		dr.Strong = &e
	}
	a.strata(&dr, pairs)
	// A subset cannot carry a verdict when the whole direction has too few
	// stations: the strata, the strong-signal row and the drift check are all
	// subsets of the overall pairs.
	if dr.Overall.Verdict == VerdictTooFew {
		for _, e := range []*Estimate{dr.Strong, dr.Balanced} {
			if e != nil {
				e.Verdict, e.Nominal = VerdictTooFew, false
			}
		}
		for _, fam := range [][]Stratum{dr.Sectors, dr.Distance, dr.PathClass, dr.Hours} {
			for i := range fam {
				fam[i].Est.Verdict, fam[i].Est.Nominal = VerdictTooFew, false
			}
		}
	}
	dr.Coverage = a.coverage(dir, rds)
	dr.Stations = stationPoints(dir, rds)
	return dr
}

// stationPoints averages every located report per counterpart and side.
func stationPoints(dir string, rds []runData) []StationPoint {
	type acc struct {
		sp         StationPoint
		sumA, sumB float64
	}
	m := map[string]*acc{}
	for _, rd := range rds {
		for _, ob := range rd.obs {
			if ob.Dir != dir || !ob.HasLoc {
				continue
			}
			x := m[ob.Counterpart]
			if x == nil {
				x = &acc{sp: StationPoint{Station: ob.Counterpart, DistKm: ob.DistKm, AzDeg: ob.AzDeg}}
				m[ob.Counterpart] = x
			}
			switch ob.Side {
			case SideA:
				x.sp.NA++
				x.sumA += float64(ob.SNR)
			case SideB:
				x.sp.NB++
				x.sumB += float64(ob.SNR)
			}
		}
	}
	out := make([]StationPoint, 0, len(m))
	for _, x := range m {
		if x.sp.NA > 0 {
			x.sp.SNRA = x.sumA / float64(x.sp.NA)
		}
		if x.sp.NB > 0 {
			x.sp.SNRB = x.sumB / float64(x.sp.NB)
		}
		out = append(out, x.sp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Station < out[j].Station })
	return out
}

// blockPoints summarises each block of a run. The direction shown is TX when the
// block has any TX report, else RX.
func blockPoints(rd runData) []BlockPoint {
	out := make([]BlockPoint, 0, len(rd.run.Blocks))
	for _, b := range rd.run.Blocks {
		var tx, rx []Obs
		for _, ob := range rd.obs {
			if ob.Block != b.Index {
				continue
			}
			if ob.Dir == DirTX {
				tx = append(tx, ob)
			} else {
				rx = append(rx, ob)
			}
		}
		dir, sel := DirTX, tx
		if len(tx) == 0 {
			dir, sel = DirRX, rx
		}
		mid := b.Start.Add(b.End.Sub(b.Start) / 2)
		bp := BlockPoint{Run: rd.run.ID, Index: b.Index, Side: b.Side, Mid: mid, Reports: len(sel),
			SunElev: SunElevation(mid, rd.run.Lat, rd.run.Lon)}
		st := map[string]bool{}
		sum := 0.0
		for _, ob := range sel {
			st[ob.Counterpart] = true
			sum += float64(ob.SNR)
		}
		bp.Stations = len(st)
		if len(sel) > 0 {
			bp.MeanSNR = sum / float64(len(sel))
		}
		n, ds := 0, 0.0
		for _, ip := range rd.pairs {
			if ip.Dir == dir && maxInt(ip.ka, ip.kb) == b.Index {
				n++
				ds += ip.Delta
			}
		}
		if n > 0 {
			bp.MeanDelta, bp.HasDelta = ds/float64(n), true
		}
		out = append(out, bp)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// mergeSource combines the RX sources of pooled runs.
func mergeSource(cur, src string, first bool) string {
	switch {
	case first:
		return src
	case cur == src:
		return cur
	}
	return RXMixed
}

// RXSourceText is the line that says where the RX data come from. n is the number
// of decode observations.
func RXSourceText(src string, n int) string {
	switch src {
	case RXDecodes:
		return fmt.Sprintf("RX: WSJT-X decodes from the 75auto recording (%d decodes in RX slots)", n)
	case RXPSK:
		return "RX: PSK Reporter reports (each station about once per 20 minutes, so few or no pairs)"
	case RXMixed:
		return fmt.Sprintf("RX: mixed sources, WSJT-X decodes in some runs (%d decodes in RX slots) and PSK Reporter reports in the others", n)
	}
	return ""
}
