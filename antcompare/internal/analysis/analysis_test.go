package analysis

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

var t0 = time.Date(2026, 6, 20, 20, 0, 0, 0, time.UTC)

const (
	homeLat = 52.2
	homeLon = 7.9
)

// dest is the point at bearing brg (deg) and distance km from (lat, lon).
func dest(lat, lon, brg, km float64) (float64, float64) {
	d := km / 6371.0
	p1, l1, b := lat*d2r, lon*d2r, brg*d2r
	p2 := math.Asin(math.Sin(p1)*math.Cos(d) + math.Cos(p1)*math.Sin(d)*math.Cos(b))
	l2 := l1 + math.Atan2(math.Sin(b)*math.Sin(d)*math.Cos(p1), math.Cos(d)-math.Sin(p1)*math.Sin(p2))
	return p2 / d2r, math.Mod(l2/d2r+540, 360) - 180
}

type simCfg struct {
	seed    uint64
	nSta    int
	nBlocks int
	pObs    float64
	alpha   float64 // B minus A
	gamma   float64 // effect of the secondary call
	drift   float64 // dB per block
	noise   float64
	het     float64 // station-specific antenna effect sd
	callB   string  // "" = one call
	swapAt  int     // block index at which the call mapping swaps (-1 never)
	ordered bool    // special design: one pair per station, 70 % A first
}

func simRun(c simCfg) Run {
	rng := rand.New(rand.NewPCG(c.seed, 99))
	r := Run{ID: fmt.Sprintf("sim%d", c.seed), Band: "40m", Loc: "JO32WE", Lat: homeLat, Lon: homeLon,
		A: Antenna{Port: "3", Label: "vertical"}, B: Antenna{Port: "6", Label: "dipole"},
		CallA: "DL9ET", CallB: c.callB, Start: t0, End: t0.Add(time.Duration(c.nBlocks) * 2 * time.Minute)}
	callOf := func(k int, side string) string {
		if c.callB == "" {
			return ""
		}
		swapped := c.swapAt >= 0 && k >= c.swapAt
		if (side == SideB) != swapped {
			return c.callB
		}
		return "DL9ET"
	}
	for k := 0; k < c.nBlocks; k++ {
		side := SideA
		if k%2 == 1 {
			side = SideB
		}
		r.Blocks = append(r.Blocks, Block{Index: k, Side: side, Call: callOf(k, side),
			Start: t0.Add(time.Duration(k) * 2 * time.Minute), End: t0.Add(time.Duration(k+1) * 2 * time.Minute),
			TXSlots: 4, RXSlots: 4})
	}
	for i := 0; i < c.nSta; i++ {
		name := fmt.Sprintf("S%03d", i)
		base := -12 + 6*rng.NormFloat64()
		h := c.het * rng.NormFloat64()
		az, km := rng.Float64()*360, 200+rng.Float64()*6000
		lat, lon := dest(homeLat, homeLon, az, km)
		var ks []int
		if c.ordered {
			j := 2 * rng.IntN(c.nBlocks/2-2)
			if i%10 < 7 {
				ks = []int{j, j + 1}
			} else {
				ks = []int{j + 1, j + 2}
			}
		} else {
			for k := 0; k < c.nBlocks; k++ {
				if rng.Float64() < c.pObs {
					ks = append(ks, k)
				}
			}
		}
		for _, k := range ks {
			b := r.Blocks[k]
			snr := base + c.drift*float64(k) + c.noise*rng.NormFloat64()
			if b.Side == SideB {
				snr += c.alpha + h
			}
			if b.Call != "" && b.Call == c.callB {
				snr += c.gamma
			}
			r.Obs = append(r.Obs, Obs{Dir: DirTX, Counterpart: name, Side: b.Side, Call: b.Call, Block: k,
				Slot: b.Start.Add(30 * time.Second), SNR: int(math.Round(snr)), HasLoc: true, Lat: lat, Lon: lon,
				DistKm: km, AzDeg: az, Offset: 1.5})
		}
	}
	return r
}

func fast() Options { return Options{Bootstrap: 400, BootstrapStr: 50} }

func TestRecoverAlphaGamma(t *testing.T) {
	r := simRun(simCfg{seed: 1, nSta: 80, nBlocks: 48, pObs: 0.4, alpha: 2, gamma: -1.5, noise: 2, het: 1, callB: "DL9ET/P", swapAt: 24})
	res := Analyze([]Run{r}, Options{})
	d := res.TX
	if d.Alpha == nil || d.Gamma == nil {
		t.Fatal("alpha/gamma missing")
	}
	if math.Abs(d.Alpha.Theta-2) > 0.4 {
		t.Errorf("alpha %.2f want ~2", d.Alpha.Theta)
	}
	if math.Abs(d.Gamma.Theta+1.5) > 0.4 {
		t.Errorf("gamma %.2f want ~-1.5", d.Gamma.Theta)
	}
	if !(d.Alpha.CILo < 2 && 2 < d.Alpha.CIHi) || !(d.Gamma.CILo < -1.5 && -1.5 < d.Gamma.CIHi) {
		t.Errorf("CI misses truth: alpha [%.2f %.2f] gamma [%.2f %.2f]", d.Alpha.CILo, d.Alpha.CIHi, d.Gamma.CILo, d.Gamma.CIHi)
	}
	if d.Alpha.Verdict != VerdictBBetter || d.CallMixed {
		t.Errorf("verdict %q mixed %v", d.Alpha.Verdict, d.CallMixed)
	}
	if res.Runs[0].Mapping != 0 {
		t.Errorf("mapping %d, want 0 (both)", res.Runs[0].Mapping)
	}
}

func TestOneMappingIsCallMixed(t *testing.T) {
	r := simRun(simCfg{seed: 2, nSta: 40, nBlocks: 40, pObs: 0.4, alpha: 1, gamma: 1, noise: 2, callB: "DL9ET/P", swapAt: -1})
	res := Analyze([]Run{r}, fast())
	if res.TX.Alpha != nil || !res.TX.CallMixed {
		t.Errorf("alpha %v mixed %v", res.TX.Alpha, res.TX.CallMixed)
	}
	if res.Runs[0].Mapping != 1 {
		t.Errorf("mapping %d", res.Runs[0].Mapping)
	}
	// one call: no mixing flag
	r = simRun(simCfg{seed: 2, nSta: 40, nBlocks: 40, pObs: 0.4, alpha: 1, noise: 2})
	if res := Analyze([]Run{r}, fast()); res.TX.CallMixed || res.Runs[0].Mapping != 0 {
		t.Errorf("one-call run flagged mixed")
	}
}

// A control run keeps antenna A for both calls: B minus A is the call effect itself,
// marked as such, and not flagged as mixing antenna and call.
func TestControlRunIsMarked(t *testing.T) {
	r := simRun(simCfg{seed: 2, nSta: 40, nBlocks: 40, pObs: 0.4, gamma: 1, noise: 2, callB: "DL9ET/B", swapAt: -1})
	r.Control = "calls"
	res := Analyze([]Run{r}, fast())
	if !res.TX.Control || res.TX.CallMixed {
		t.Errorf("control %v mixed %v", res.TX.Control, res.TX.CallMixed)
	}
	r.Control = ""
	if res := Analyze([]Run{r}, fast()); res.TX.Control || !res.TX.CallMixed {
		t.Errorf("normal run: control %v mixed %v", res.TX.Control, res.TX.CallMixed)
	}
}

func TestBalancedCancelsDrift(t *testing.T) {
	r := simRun(simCfg{seed: 3, nSta: 100, nBlocks: 60, alpha: 1, drift: 1, noise: 0.3, ordered: true})
	res := Analyze([]Run{r}, fast())
	d := res.TX
	if d.Balanced == nil {
		t.Fatal("balanced missing")
	}
	naive, bal := math.Abs(d.Overall.Theta-1), math.Abs(d.Balanced.Theta-1)
	t.Logf("naive bias %.3f balanced bias %.3f", naive, bal)
	if bal >= naive || bal > 0.15 || naive < 0.25 {
		t.Errorf("balanced %.3f naive %.3f", bal, naive)
	}
	if !d.DriftFlag {
		t.Errorf("expected drift flag (difference %.2f, half-width %.2f)", d.Balanced.Theta-d.Overall.Theta, (d.Overall.CIHi-d.Overall.CILo)/2)
	}
}

func TestCICoverage(t *testing.T) {
	hit := 0
	const N = 200
	for s := 0; s < N; s++ {
		r := simRun(simCfg{seed: uint64(1000 + s), nSta: 40, nBlocks: 40, pObs: 0.4, alpha: 1, noise: 2, het: 1.5})
		res := Analyze([]Run{r}, Options{Bootstrap: 300, BootstrapStr: 20})
		if e := res.TX.Overall; e.CILo <= 1 && 1 <= e.CIHi {
			hit++
		}
	}
	cov := float64(hit) / N
	t.Logf("coverage %.3f", cov)
	if cov < 0.90 || cov > 0.99 {
		t.Errorf("coverage %.3f outside 0.90-0.99", cov)
	}
}

func TestHolm(t *testing.T) {
	got := holm([]float64{0.03, 0.04, 0.01, 0.005})
	want := []float64{0.06, 0.06, 0.03, 0.02}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-12 {
			t.Errorf("holm[%d] = %v want %v", i, got[i], want[i])
		}
	}
	if g := holm([]float64{0.3, 0.4}); math.Abs(g[0]-0.6) > 1e-12 || math.Abs(g[1]-0.6) > 1e-12 {
		t.Errorf("monotone/clip: %v", g)
	}
	if len(holm(nil)) != 0 {
		t.Error("empty")
	}
}

func TestStrataHolmApplied(t *testing.T) {
	r := simRun(simCfg{seed: 5, nSta: 120, nBlocks: 48, pObs: 0.5, alpha: 3, noise: 1})
	res := Analyze([]Run{r}, Options{Bootstrap: 400}) // default 1000 per stratum: p resolution for Holm
	if len(res.TX.Sectors) != 8 || len(res.TX.Distance) != 4 || len(res.TX.PathClass) != 4 {
		t.Fatalf("family sizes %d %d %d", len(res.TX.Sectors), len(res.TX.Distance), len(res.TX.PathClass))
	}
	for _, s := range res.TX.Sectors {
		if s.Est.Verdict == VerdictTooFew {
			continue
		}
		if s.Est.PHolm < s.Est.P-1e-12 {
			t.Errorf("sector %s PHolm %v < P %v", s.Key, s.Est.PHolm, s.Est.P)
		}
		if s.Est.Verdict != VerdictBBetter {
			t.Errorf("sector %s verdict %q", s.Key, s.Est.Verdict)
		}
	}
	if len(res.TX.Hours) == 0 || res.TX.Hours[0].Key != "20" {
		t.Errorf("hours %+v", res.TX.Hours)
	}
}

func TestMinimumSamples(t *testing.T) {
	r := simRun(simCfg{seed: 6, nSta: 10, nBlocks: 40, pObs: 0.6, alpha: 3, noise: 0.5})
	res := Analyze([]Run{r}, fast())
	if res.TX.Overall.Stations >= 15 || res.TX.Overall.Verdict != VerdictTooFew {
		t.Errorf("overall %d stations verdict %q", res.TX.Overall.Stations, res.TX.Overall.Verdict)
	}
	for _, s := range res.TX.Sectors {
		if s.Est.Stations < 8 && s.Est.Verdict != VerdictTooFew {
			t.Errorf("sector %s %d stations %q", s.Key, s.Est.Stations, s.Est.Verdict)
		}
	}
	// 15+ stations: a verdict
	r = simRun(simCfg{seed: 6, nSta: 30, nBlocks: 40, pObs: 0.6, alpha: 3, noise: 0.5})
	if v := Analyze([]Run{r}, fast()).TX.Overall.Verdict; v != VerdictBBetter {
		t.Errorf("verdict %q", v)
	}
}

func TestEqualAndUnclear(t *testing.T) {
	r := simRun(simCfg{seed: 7, nSta: 60, nBlocks: 48, pObs: 0.5, alpha: 0, noise: 1})
	if v := Analyze([]Run{r}, fast()).TX.Overall.Verdict; v != VerdictEqual {
		t.Errorf("verdict %q", v)
	}
	r = simRun(simCfg{seed: 7, nSta: 20, nBlocks: 20, pObs: 0.4, alpha: 0.3, noise: 4, het: 3})
	if v := Analyze([]Run{r}, fast()).TX.Overall.Verdict; v != VerdictUnclear {
		t.Errorf("verdict %q", v)
	}
}

func TestDeterministic(t *testing.T) {
	r := simRun(simCfg{seed: 8, nSta: 50, nBlocks: 40, pObs: 0.4, alpha: 1, gamma: 1, noise: 2, callB: "DL9ET/P", swapAt: 20})
	o := Options{Bootstrap: 200, BootstrapStr: 50, DipoleWireAz: math.NaN()}
	a, err := json.Marshal(Analyze([]Run{r}, o))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(Analyze([]Run{r}, o))
	if string(a) != string(b) {
		t.Error("output differs between runs")
	}
}

func TestPairing(t *testing.T) {
	r := Run{ID: "p", Lat: homeLat, Lon: homeLon, Start: t0, End: t0.Add(16 * time.Minute), CallB: "X/P"}
	for k := 0; k < 8; k++ {
		side, call := SideA, "X"
		if k%2 == 1 {
			side, call = SideB, "X/P"
		}
		r.Blocks = append(r.Blocks, Block{Index: k, Side: side, Call: call,
			Start: t0.Add(time.Duration(k) * 2 * time.Minute), End: t0.Add(time.Duration(k+1) * 2 * time.Minute)})
	}
	add := func(dir, cp string, k, snr int) {
		b := r.Blocks[k]
		r.Obs = append(r.Obs, Obs{Dir: dir, Counterpart: cp, Side: b.Side, Call: b.Call, Block: k, Slot: b.Start, SNR: snr})
	}
	add(DirTX, "A1", 0, -10)
	add(DirTX, "A1", 0, -10) // duplicate, ignored
	add(DirTX, "A1", 1, -6)
	add(DirTX, "A1", 2, -12)
	add(DirTX, "A1", 3, -10)
	add(DirTX, "B1", 0, -10) // B1: only A0 and B3: gap 3 allowed for TX
	add(DirTX, "B1", 3, -4)
	add(DirRX, "B1", 0, -10) // RX gap 3: no pair
	add(DirRX, "B1", 3, -4)
	add(DirRX, "C1", 5, -10) // RX adjacent
	add(DirRX, "C1", 6, -7)
	res := Analyze([]Run{r}, fast())
	pairs := map[string][]Pair{}
	for _, p := range res.TX.Pairs {
		pairs[p.Station] = append(pairs[p.Station], p)
	}
	if len(pairs["A1"]) != 2 {
		t.Fatalf("A1 pairs %+v", pairs["A1"])
	}
	for _, p := range pairs["A1"] {
		if p.Gap != 1 || !p.AFirst || p.X != 1 {
			t.Errorf("pair %+v", p)
		}
	}
	if d := pairs["A1"][0].Delta + pairs["A1"][1].Delta; d != 4+2 {
		t.Errorf("deltas sum %v", d)
	}
	if len(pairs["B1"]) != 1 || pairs["B1"][0].Gap != 3 || pairs["B1"][0].Delta != 6 {
		t.Errorf("B1 %+v", pairs["B1"])
	}
	if res.TX.Reports[SideA] != 3 { // A1: block 0 (deduped) and 2, B1: block 0
		t.Errorf("reports %v", res.TX.Reports)
	}
	if len(res.RX.Pairs) != 1 || res.RX.Pairs[0].Station != "C1" || res.RX.Pairs[0].AFirst || res.RX.Pairs[0].X != 0 {
		t.Errorf("rx pairs %+v", res.RX.Pairs)
	}
	if res.TX.GapHist[1] != 2 || res.TX.GapHist[3] != 1 {
		t.Errorf("gap hist %v", res.TX.GapHist)
	}
}

func TestTwentyStationsExact(t *testing.T) {
	r := Run{ID: "e", Lat: homeLat, Lon: homeLon, Start: t0, End: t0.Add(4 * time.Minute)}
	for k := 0; k < 2; k++ {
		side := []string{SideA, SideB}[k]
		r.Blocks = append(r.Blocks, Block{Index: k, Side: side, Start: t0.Add(time.Duration(k) * 2 * time.Minute),
			End: t0.Add(time.Duration(k+1) * 2 * time.Minute), TXSlots: 4, RXSlots: 4})
	}
	for i := 0; i < 20; i++ {
		cp := fmt.Sprintf("T%d", i)
		r.Obs = append(r.Obs, Obs{Dir: DirTX, Counterpart: cp, Side: SideA, Block: 0, Slot: t0, SNR: -10, Offset: 30},
			Obs{Dir: DirTX, Counterpart: cp, Side: SideB, Block: 1, Slot: t0.Add(2 * time.Minute), SNR: -8, Offset: -5})
	}
	res := Analyze([]Run{r}, fast())
	e := res.TX.Overall
	if e.Theta != 2 || e.CILo != 2 || e.CIHi != 2 || e.Better != 20 || e.Stations != 20 || e.Verdict != VerdictBBetter {
		t.Errorf("%+v", e)
	}
	if res.OffsetHist[DirTX][20] != 20 || res.OffsetHist[DirTX][-2] != 20 {
		t.Errorf("offset hist %v", res.OffsetHist)
	}
	if res.RX.Overall.Verdict != VerdictTooFew {
		t.Errorf("rx %q", res.RX.Overall.Verdict)
	}
	if len(res.Blocks) != 2 || !res.Blocks[1].HasDelta || res.Blocks[1].MeanDelta != 2 || res.Blocks[0].HasDelta ||
		res.Blocks[0].Stations != 20 || res.Blocks[1].MeanSNR != -8 {
		t.Errorf("blocks %+v", res.Blocks)
	}
}

func TestSignP(t *testing.T) {
	if p := signP(3, 9); math.Abs(p-2*299.0/4096) > 1e-9 {
		t.Errorf("signP(3,9) = %v", p)
	}
	if signP(0, 0) != 1 || signP(5, 5) != 1 {
		t.Error("ties")
	}
	if p := signP(0, 10); math.Abs(p-2.0/1024) > 1e-12 {
		t.Errorf("signP(0,10) = %v", p)
	}
}

func TestCoverage(t *testing.T) {
	r := Run{ID: "c", Lat: homeLat, Lon: homeLon, Start: t0, End: t0.Add(30 * time.Minute)}
	r.Blocks = []Block{
		{Index: 0, Side: SideA, Start: t0, End: t0.Add(15 * time.Minute), TXSlots: 4},
		{Index: 1, Side: SideB, Start: t0.Add(15 * time.Minute), End: t0.Add(30 * time.Minute), TXSlots: 4},
	}
	add := func(cp string, k int, az, km float64) {
		b := r.Blocks[k]
		r.Obs = append(r.Obs, Obs{Dir: DirTX, Counterpart: cp, Side: b.Side, Block: k, Slot: b.Start.Add(time.Minute),
			SNR: -10, HasLoc: true, AzDeg: az, DistKm: km})
	}
	add("C1", 0, 10, 1000)
	add("C1", 1, 10, 1000)
	for i := 0; i < 3; i++ {
		add(fmt.Sprintf("A%d", i), 0, 90, 2000+float64(i)*100)
	}
	for i := 0; i < 9; i++ {
		add(fmt.Sprintf("B%d", i), 1, 90, 3000+float64(i)*100)
	}
	res := Analyze([]Run{r}, fast())
	c := res.TX.Coverage
	if len(c.Windows) != 1 || c.Windows[0].DistinctA != 4 || c.Windows[0].DistinctB != 10 ||
		c.Windows[0].SlotsA != 4 || c.Windows[0].SlotsB != 4 {
		t.Fatalf("windows %+v", c.Windows)
	}
	if c.OnlyA != 3 || c.OnlyB != 9 || math.Abs(c.SignP-0.146) > 0.001 {
		t.Errorf("only %d %d p %v", c.OnlyA, c.OnlyB, c.SignP)
	}
	if c.RateA != 1 || c.RateB != 2.5 || c.Ratio != 2.5 {
		t.Errorf("rates %v %v ratio %v", c.RateA, c.RateB, c.Ratio)
	}
	var e SectorDist
	for _, s := range c.BestDist {
		if s.Sector == "E" {
			e = s
		}
	}
	if e.CountA != 3 || e.CountB != 9 || e.MaxA != 2200 || e.MaxB != 3800 || e.P90B != 3800 || e.P90A != 2200 {
		t.Errorf("sector E %+v", e)
	}
	if len(c.BestDist) != 8 {
		t.Errorf("best dist len %d", len(c.BestDist))
	}
}

func TestCoverageProrate(t *testing.T) {
	r := Run{ID: "c", Start: t0, End: t0.Add(60 * time.Minute)}
	r.Blocks = []Block{{Index: 0, Side: SideA, Start: t0.Add(20 * time.Minute), End: t0.Add(40 * time.Minute), TXSlots: 8}}
	c := Analyze([]Run{r}, fast()).TX.Coverage
	if len(c.Windows) != 2 || c.Windows[0].SlotsA != 4 || c.Windows[1].SlotsA != 4 {
		t.Errorf("windows %+v", c.Windows)
	}
}

func TestSun(t *testing.T) {
	sol := time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC)
	lat, lon := subsolar(sol)
	if math.Abs(lat-23.43) > 0.15 || math.Abs(lon-0.43) > 0.15 {
		t.Errorf("solstice subsolar %.2f %.2f", lat, lon)
	}
	if lat, _ := subsolar(time.Date(2026, 3, 20, 14, 46, 0, 0, time.UTC)); math.Abs(lat) > 0.1 {
		t.Errorf("equinox decl %.2f", lat)
	}
	for _, c := range []struct{ lat, lon, want float64 }{
		{23.43, 0.43, 90}, {51.5, 0.43, 90 - (51.5 - 23.43)}, {-30, 0.43, 90 - (23.43 + 30)},
	} {
		if got := SunElevation(sol, c.lat, c.lon); math.Abs(got-c.want) > 0.5 {
			t.Errorf("elev(%v,%v) = %.2f want %.2f", c.lat, c.lon, got, c.want)
		}
	}
	// antipode region: lat 0, lon 180.43 -> z from cos z = -cos(23.43)
	if got, want := SunElevation(sol, 0, 180.43), 90-math.Acos(-math.Cos(23.43*d2r))/d2r; math.Abs(got-want) > 0.5 {
		t.Errorf("night elev %.2f want %.2f", got, want)
	}
}

func TestClassifyPath(t *testing.T) {
	sol := time.Date(2026, 6, 21, 12, 0, 0, 0, time.UTC)
	eq := time.Date(2026, 3, 20, 6, 0, 0, 0, time.UTC) // sunrise on the Greenwich meridian
	cases := []struct {
		name string
		t    time.Time
		a, b [2]float64
		want string
	}{
		{"day", sol, [2]float64{52, 8}, [2]float64{40, -10}, PathDay},
		{"night", sol, [2]float64{0, 180}, [2]float64{-10, 170}, PathNight},
		{"mixed", sol, [2]float64{52, 8}, [2]float64{0, 180}, PathMixed},
		{"greyline", eq, [2]float64{0, 0}, [2]float64{0, 180}, PathGreyline},
		{"greyline other end", eq, [2]float64{0, 180}, [2]float64{0, 0}, PathGreyline},
	}
	for _, c := range cases {
		if got := ClassifyPath(c.t, c.a[0], c.a[1], c.b[0], c.b[1]); got != c.want {
			t.Errorf("%s: %s (elev %.1f / %.1f)", c.name, got, SunElevation(c.t, c.a[0], c.a[1]), SunElevation(c.t, c.b[0], c.b[1]))
		}
	}
}

func TestMultiRunPooling(t *testing.T) {
	r1 := simRun(simCfg{seed: 11, nSta: 30, nBlocks: 40, pObs: 0.4, alpha: 1, noise: 2})
	r2 := simRun(simCfg{seed: 11, nSta: 30, nBlocks: 40, pObs: 0.4, alpha: 1, noise: 2})
	r2.ID = "other"
	res := Analyze([]Run{r1, r2}, fast())
	if len(res.Runs) != 2 || res.TX.Overall.Stations > 30 {
		t.Errorf("runs %d stations %d (clusters are station calls across runs)", len(res.Runs), res.TX.Overall.Stations)
	}
	if res.Band != "40m" || !res.Start.Equal(t0) || res.Options.SeedKey != "sim11,other" {
		t.Errorf("band %q start %v seed %q", res.Band, res.Start, res.Options.SeedKey)
	}
	if Analyze(nil, Options{}).TX.Overall.Verdict != "" && Analyze(nil, Options{}).TX.Overall.Stations != 0 {
		t.Error("empty input")
	}
}

// TestTXTimeLimit: with 5-minute blocks a gap of 3 blocks is 15 minutes, above
// the 6-minute TX limit; a gap of 1 (5 minutes) still pairs.
func TestTXTimeLimit(t *testing.T) {
	r := Run{ID: "tl", Lat: homeLat, Lon: homeLon, Start: t0, End: t0.Add(30 * time.Minute)}
	for k := 0; k < 6; k++ {
		side := SideA
		if k%2 == 1 {
			side = SideB
		}
		r.Blocks = append(r.Blocks, Block{Index: k, Side: side,
			Start: t0.Add(time.Duration(k) * 5 * time.Minute), End: t0.Add(time.Duration(k+1) * 5 * time.Minute)})
	}
	add := func(cp string, k, snr int) {
		b := r.Blocks[k]
		r.Obs = append(r.Obs, Obs{Dir: DirTX, Counterpart: cp, Side: b.Side, Block: k, Slot: b.Start, SNR: snr})
	}
	add("FAR", 0, -10)
	add("FAR", 3, -4)
	add("NEAR", 2, -10)
	add("NEAR", 3, -4)
	res := Analyze([]Run{r}, fast())
	if len(res.TX.Pairs) != 1 || res.TX.Pairs[0].Station != "NEAR" {
		t.Errorf("pairs %+v", res.TX.Pairs)
	}
	// a longer limit admits the gap-3 pair
	o := fast()
	o.MaxGapTXTime = 20 * time.Minute
	if n := len(Analyze([]Run{r}, o).TX.Pairs); n != 2 {
		t.Errorf("20 min limit: %d pairs", n)
	}
}

// TestOneStationNoP: a single cluster has no bootstrap spread, so p is 1 and the
// interval collapses to the estimate.
func TestOneStationNoP(t *testing.T) {
	a := analyzer{o: fast().withDefaults(nil)}
	e := a.estimate([]Pair{{Station: "X", Delta: 3}, {Station: "X", Delta: 5}}, 200, DirTX, "k")
	if e.P != 1 || e.CILo != 4 || e.CIHi != 4 || e.Theta != 4 {
		t.Errorf("%+v", e)
	}
}

// TestStrataNeedOverallMinimum: with fewer than MinStations stations overall no
// stratum, strong-signal or balanced row carries a verdict, even when the
// stratum itself has enough stations and pairs.
func TestStrataNeedOverallMinimum(t *testing.T) {
	r := simRun(simCfg{seed: 11, nSta: 12, nBlocks: 60, pObs: 0.7, alpha: 4, noise: 0.5})
	res := Analyze([]Run{r}, fast())
	if res.TX.Overall.Verdict != VerdictTooFew {
		t.Fatalf("overall %+v", res.TX.Overall)
	}
	for _, fam := range [][]Stratum{res.TX.Sectors, res.TX.Distance, res.TX.PathClass, res.TX.Hours} {
		for _, s := range fam {
			if s.Est.Verdict != VerdictTooFew {
				t.Errorf("stratum %s: %q (%d stations, %d pairs)", s.Key, s.Est.Verdict, s.Est.Stations, s.Est.Pairs)
			}
		}
	}
	if res.TX.Strong != nil && res.TX.Strong.Verdict != VerdictTooFew {
		t.Errorf("strong %q", res.TX.Strong.Verdict)
	}
	if len(res.TX.Stations) != 12 {
		t.Errorf("stations %d", len(res.TX.Stations))
	}
}
