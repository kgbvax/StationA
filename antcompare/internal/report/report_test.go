package report

import (
	"bytes"
	"flag"
	"fmt"
	"html"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/export"
)

var update = flag.Bool("update", false, "rewrite testdata/golden.html and testdata/golden.de.html")

var t0 = time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)

func est(st, pr int, theta, lo, hi float64, verdict string) analysis.Estimate {
	return analysis.Estimate{Stations: st, Pairs: pr, Theta: theta, PairMean: theta, Median: theta, CILo: lo, CIHi: hi,
		P: 0.012, PHolm: 0.048, Better: st / 2, Worse: st / 5, Verdict: verdict}
}

func dirFixture(dir string, shift float64) analysis.DirResult {
	dr := analysis.DirResult{
		Dir:       dir,
		Reports:   map[string]int{"A": 420, "B": 398},
		Overall:   est(48, 190, 1.4+shift, 0.6+shift, 2.2+shift, analysis.VerdictBBetter),
		Alpha:     ptr(est(48, 190, 1.1+shift, 0.1, 2.0, analysis.VerdictBBetter)),
		Gamma:     ptr(est(48, 190, 0.3, -0.6, 1.2, analysis.VerdictUnclear)),
		Balanced:  ptr(est(30, 80, 0.9, -0.2, 2.0, analysis.VerdictUnclear)),
		Strong:    ptr(est(20, 60, 0.4, -0.5, 1.3, analysis.VerdictEqual)),
		CallMixed: true,
		DriftFlag: true,
		GapHist:   map[int]int{1: 80, 2: 60, 3: 50},
	}
	names := []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}
	for i, n := range names {
		v := analysis.VerdictBBetter
		if i%3 == 1 {
			v = analysis.VerdictTooFew
		}
		th := float64(i-3)*0.9 + shift
		dr.Sectors = append(dr.Sectors, analysis.Stratum{Key: n, Label: n, Est: est(10, 20, th, th-1.2, th+1.4, v)})
	}
	dr.Sectors[5].Est = analysis.Estimate{} // no data in one sector
	dr.Distance = []analysis.Stratum{
		{Key: "lt500", Label: "<500", Est: est(9, 20, -0.5, -1.5, 0.4, analysis.VerdictUnclear)},
		{Key: "500-1500", Label: "500-1500", Est: est(15, 50, 1.0, 0.1, 2.0, analysis.VerdictBBetter)},
		{Key: "1500-3000", Label: "1500-3000", Est: est(12, 40, 2.0, 0.9, 3.1, analysis.VerdictBBetter)},
		{Key: "gt3000", Label: ">3000", Est: est(12, 30, 3.1, 1.5, 4.8, analysis.VerdictBBetter)},
	}
	dr.PathClass = []analysis.Stratum{{Key: "night", Label: "night", Est: est(20, 80, 1.8, 0.7, 2.9, analysis.VerdictBBetter)},
		{Key: "day", Label: "day", Est: est(10, 40, 0.2, -0.8, 1.1, analysis.VerdictEqual)}}
	for h := 16; h < 22; h++ {
		dr.Hours = append(dr.Hours, analysis.Stratum{Key: fmt.Sprint(h), Label: fmt.Sprintf("%02d", h), Est: est(10, 30, float64(h-18)*0.7, float64(h-18)*0.7-1, float64(h-18)*0.7+1.2, analysis.VerdictUnclear)})
	}
	dr.Coverage = analysis.Coverage{
		Windows: []analysis.CoverageWindow{{Start: t0, DistinctA: 20, DistinctB: 26, SlotsA: 24, SlotsB: 24}, {Start: t0.Add(30 * time.Minute), DistinctA: 18, DistinctB: 25, SlotsA: 24, SlotsB: 24}},
		RateA:   0.8, RateB: 1.05, Ratio: 1.3, RatioCILo: 1.1, RatioCIHi: 1.5, OnlyA: 7, OnlyB: 19, SignP: 0.02,
		BestDist: []analysis.SectorDist{{Sector: "N", MaxA: 5200, MaxB: 6100, P90A: 3000, P90B: 3900, CountA: 12, CountB: 15}},
	}
	for i := 0; i < 24; i++ {
		az := float64(i) * 15
		dist := 300 + float64(i)*600
		dr.Pairs = append(dr.Pairs, analysis.Pair{Run: "r1", Dir: dir, Station: fmt.Sprintf("DL%dX", i), Delta: float64(i%9) - 4 + shift,
			YA: -12 - float64(i%7), YB: -10 - float64(i%5), Gap: 1, HasLoc: true, DistKm: dist, AzDeg: az, PathClass: "night", Mid: t0})
	}
	dr.Pairs = append(dr.Pairs, analysis.Pair{Run: "r1", Dir: dir, Station: "NOLOC", Delta: 1}) // no location: no dot
	for i := 0; i < 40; i++ {
		sp := analysis.StationPoint{Station: fmt.Sprintf("ST%dY", i), DistKm: 400 + float64(i)*250, AzDeg: float64(i) * 9}
		if i%3 != 0 {
			sp.NA, sp.SNRA = 1+i%2, -20+float64(i%11)
		}
		if i%3 != 1 {
			sp.NB, sp.SNRB = 1+i%3, -18+float64(i%9)
		}
		dr.Stations = append(dr.Stations, sp)
	}
	return dr
}

func ptr(e analysis.Estimate) *analysis.Estimate { return &e }

func fixture() analysis.Result {
	res := analysis.Result{
		Band:  "40m",
		A:     analysis.Antenna{Port: "3", Label: "vertical"},
		B:     analysis.Antenna{Port: "6", Label: "fan dipole"},
		Start: t0, End: t0.Add(90 * time.Minute),
		TX: dirFixture(analysis.DirTX, 0), RX: dirFixture(analysis.DirRX, -0.3),
		OffsetHist: map[string]map[int]int{"tx": {5: 20, 6: 300, 7: 80, 10: 3}, "rx": {-1: 2, 0: 5, 13: 200, 14: 40}},
		Dropped:    map[string]map[string]int{"tx": {"no-slot": 12, "guard": 4}, "rx": {"unlabelled": 3}},
		Notes:      []string{"call change deferred once (QSO) <b>escaped</b>", "even and odd periods ok"},
		Options:    analysis.Options{HasWire: true, DipoleWireAz: 315},
		Runs:       []analysis.RunSummary{{ID: "run1", Start: t0, TX: est(48, 190, 1.4, 0.6, 2.2, analysis.VerdictBBetter), RX: est(40, 150, 0.8, 0.0, 1.6, analysis.VerdictUnclear), Mapping: 1}},
	}
	for i := 0; i < 12; i++ {
		side := "A"
		if i%2 == 1 {
			side = "B"
		}
		res.Blocks = append(res.Blocks, analysis.BlockPoint{Run: "run1", Index: i, Side: side, Mid: t0.Add(time.Duration(i) * 5 * time.Minute),
			Reports: 30, Stations: 20, MeanSNR: -14 + float64(i%4), MeanDelta: float64(i%5) - 2, HasDelta: i > 0, SunElev: 10 - float64(i)*4})
	}
	return res
}

func render(t *testing.T, res analysis.Result, m Meta) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, res, m); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

var meta = Meta{Title: "40 m vertical vs fan dipole", Generated: time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC),
	Calls: []string{"DL9ET", "DL9ET/P"}, Loc: "JO32WE", Lat: 52.25, Lon: 7.9, Pooled: true}

func checkClean(t *testing.T, out string) {
	t.Helper()
	for _, bad := range []string{"<script", `src="http`, `href="http`, "url(http", "@import", "NaN", "Inf", "src='http", "javascript:", "%!"} {
		if strings.Contains(out, bad) {
			i := strings.Index(out, bad)
			t.Errorf("output contains %q near %q", bad, out[max(0, i-60):min(len(out), i+60)])
		}
	}
	if regexp.MustCompile(`(?i)https?://`).MatchString(out) {
		t.Errorf("output contains an external URL")
	}
}

func TestRenderFull(t *testing.T) {
	out := render(t, fixture(), meta)
	text := html.UnescapeString(out)
	for _, want := range []string{"<html", "</html>", "</body>", "</head>", "<title>40 m vertical vs fan dipole</title>",
		"fan dipole stronger by 1.4 dB (95 % CI 0.6 to 2.2 dB): fan dipole better", "▲ fan dipole better", "▼ vertical better", "outward: fan dipole better", "DL9ET, DL9ET/P", "JO32WE", "also includes the effect of the callsign",
		"Drift:", "wire axis 315", "Holm", "20 minutes", "<b>escaped</b>", "run1", "no-slot", "<title>DL3X"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out, "<b>escaped") {
		t.Error("note text was not escaped")
	}
	checkClean(t, out)
	// 1 land defs + per direction: 3 maps, polar, scatter, hours, gap, offsets + 1 time series
	if got, want := strings.Count(out, "<svg"), 1+2*8+1; got != want {
		t.Errorf("svg count %d, want %d", got, want)
	}
	if got, want := strings.Count(out, "<svg"), strings.Count(out, "</svg>"); got != want {
		t.Errorf("unbalanced svg %d/%d", got, want)
	}
	if strings.Count(out, `href="#land"`) != 6 {
		t.Errorf("want 6 land uses, got %d", strings.Count(out, `href="#land"`))
	}
	if strings.Count(out, `id="land"`) != 1 {
		t.Errorf("land must be defined once")
	}
	// B minus A appears only in the explanatory sentences, never on a chart,
	// in a table or in a verdict.
	for _, bad := range []string{"B−A", "B − A", ">B better", ">A better", ", B better", ", A better"} {
		if strings.Contains(text, bad) {
			i := strings.Index(text, bad)
			t.Errorf("report contains %q near %q", bad, text[max(0, i-60):min(len(text), i+60)])
		}
	}
	if got := strings.Count(text, "B minus A"); got != 2 {
		t.Errorf("\"B minus A\" %d times, want 2 (verdict and pairing explanation)", got)
	}
	for _, want := range []string{"fan dipole − vertical (dB)", "stations: fan dipole better / vertical better", "class=\"tick hint-b\"", "class=\"tick hint-a\""} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	t.Logf("report size %d bytes", len(out))
}

func TestRenderEmpty(t *testing.T) {
	out := render(t, analysis.Result{}, Meta{})
	for _, want := range []string{"<html", "</html>", "no data", "Antenna comparison"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	checkClean(t, out)
	if got := strings.Count(out, "<svg"); got != 1 { // only the land defs
		t.Errorf("empty result: %d svg elements, want 1", got)
	}
}

func TestRenderNaNValues(t *testing.T) {
	res := fixture()
	res.TX.Overall.Theta = math.NaN()
	res.TX.Overall.CILo = math.Inf(1)
	res.TX.Pairs[0].Delta = math.NaN()
	res.TX.Pairs[1].DistKm = math.Inf(1)
	res.TX.Sectors[0].Est.Theta = math.NaN()
	res.Blocks[2].MeanSNR = math.NaN()
	res.Blocks[3].MeanDelta = math.Inf(-1)
	checkClean(t, render(t, res, meta))
}

func TestSVGEscapes(t *testing.T) {
	d := newSVG(10, 10, `a"b<c`)
	d.text(0, 0, "start", "x", "<script>alert(1)</script>")
	d.circle(1, 1, 1, "c", `"><script>`)
	out := string(d.finish())
	if strings.Contains(out, "<script") {
		t.Errorf("unescaped: %s", out)
	}
}

func TestSectorCentre(t *testing.T) {
	cases := []struct {
		s    analysis.Stratum
		want float64
	}{
		{analysis.Stratum{Key: "NE"}, 45}, {analysis.Stratum{Key: "sector-3", Label: "SW"}, 225},
		{analysis.Stratum{Key: "0-45"}, 22.5}, {analysis.Stratum{Key: "315-360"}, 337.5}, {analysis.Stratum{Key: "90"}, 90},
		{analysis.Stratum{Key: "?"}, 90},
	}
	for _, c := range cases {
		idx := 2
		if got := sectorCentre(c.s, idx); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%+v: %v want %v", c.s, got, c.want)
		}
	}
}

func TestBandRange(t *testing.T) {
	for _, c := range []struct {
		l      string
		lo, hi float64
		ok     bool
	}{{"<500", 100, 500, true}, {"500-1500", 500, 1500, true}, {">3000", 3000, 20000, true}, {"all", 0, 0, false}} {
		lo, hi, ok := bandRange(analysis.Stratum{Label: c.l})
		if lo != c.lo || hi != c.hi || ok != c.ok {
			t.Errorf("%q: %v %v %v", c.l, lo, hi, ok)
		}
	}
}

func TestDestinationRoundTrip(t *testing.T) {
	lat, lon := destination(52.25, 7.9, 90, 0)
	if math.Abs(lat-52.25) > 1e-9 || math.Abs(lon-7.9) > 1e-9 {
		t.Errorf("zero distance moved: %v %v", lat, lon)
	}
	lat, lon = destination(0, 0, 90, 111.19)
	if math.Abs(lat) > 1e-6 || math.Abs(lon-1) > 0.01 {
		t.Errorf("east 111 km: %v %v", lat, lon)
	}
}

func TestGolden(t *testing.T) {
	for _, c := range []struct{ lang, path, other string }{
		{LangEN, "testdata/golden.html", "report.de.html"},
		{LangDE, "testdata/golden.de.html", "report.html"},
	} {
		m := meta
		m.Lang, m.Other = c.lang, c.other
		out := render(t, fixture(), m)
		if *update {
			if err := os.MkdirAll("testdata", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(c.path, []byte(out), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(c.path)
		if err != nil {
			t.Fatalf("%v (run go test -update)", err)
		}
		if string(want) != out {
			t.Errorf("output differs from %s (run go test -update and review the diff)", c.path)
		}
	}
}

func TestRenderGerman(t *testing.T) {
	m := meta
	m.Lang, m.Other = LangDE, "report.html"
	out := render(t, fixture(), m)
	checkClean(t, out)
	text := html.UnescapeString(out)
	for _, want := range []string{`<html lang="de">`, `<a href="report.html" hreflang="en" lang="en">English version</a>`,
		"Fächerdipol um 1,4 dB stärker (95-%-Vertrauensbereich 0,6 bis 2,2 dB): Fächerdipol besser",
		"▲ Fächerdipol besser", "▼ Vertikal besser", "Drahtachse 315°/135°", "Breitseite", "21.11.2026 09:00 UTC",
		"Sektoren (Azimut von meiner Station)", "<td>NO</td>", "<td>Nacht</td>", "<td>no-slot</td>",
		"[+0,6; +2,2]", "1,30 [1,10; 1,50]", "Rufzeicheneffekt (gamma, Rufzeichen B minus Rufzeichen A): Rufzeichen DL9ET/P um 0,3 dB stärker",
		"Holm-Korrektur", "mindestens 0,5 dB", "Entfernung (km, logarithmisch)"} {
		if !strings.Contains(text, want) {
			t.Errorf("German report: missing %q", want)
		}
	}
	for _, bad := range []string{"stronger", " better", "no data", "stations", "1.4 dB"} {
		if strings.Contains(text, bad) {
			i := strings.Index(text, bad)
			t.Errorf("German report contains %q near %q", bad, text[max(0, i-60):min(len(text), i+60)])
		}
	}
	if got := strings.Count(text, "B minus A"); got != 2 {
		t.Errorf("\"B minus A\" %d times, want 2", got)
	}
	// The English report links to the German one.
	en := render(t, fixture(), Meta{Other: "report.de.html"})
	if !strings.Contains(en, `<html lang="en">`) || !strings.Contains(en, `<a href="report.de.html" hreflang="de" lang="de">Deutsche Fassung</a>`) {
		t.Error("English report: no lang or no link to the German report")
	}
}

// TestRenderNoData checks the empty-chart text: one prefix, in the report language.
func TestRenderNoData(t *testing.T) {
	res := fixture()
	res.Blocks = nil
	en := html.UnescapeString(render(t, res, meta))
	if got := strings.Count(en, `class="nodata">no data: `); got == 0 {
		t.Error("English report: no empty-chart text")
	}
	if strings.Contains(en, "no data: no data") {
		t.Error("English report: double prefix")
	}
	m := meta
	m.Lang = LangDE
	de := html.UnescapeString(render(t, res, m))
	if !strings.Contains(de, `class="nodata">keine Daten: keine Blöcke`) {
		t.Error("German report: no German empty-chart text")
	}
	if strings.Contains(de, "no data") {
		t.Error("German report contains \"no data\"")
	}
}

func TestLangPath(t *testing.T) {
	for _, c := range []struct{ p, lang, want string }{
		{"report.html", LangEN, "report.html"}, {"report.html", "", "report.html"},
		{"report.html", LangDE, "report.de.html"}, {"/x/pooled-1.html", LangDE, "/x/pooled-1.de.html"}, {"out", LangDE, "out.de"},
	} {
		if got := LangPath(c.p, c.lang); got != c.want {
			t.Errorf("LangPath(%q, %q) = %q, want %q", c.p, c.lang, got, c.want)
		}
	}
}

func TestNoteTranslation(t *testing.T) {
	l := newLoc(LangDE)
	if got := l.dropReason(export.DropNoSlot); got != "kein passender eigener Slot" {
		t.Errorf("dropReason = %q", got)
	}
	en := newLoc(LangEN)
	if got := en.note("transmitted periods: 40, in odd slots: 20"); got != "transmitted periods: 40, in odd periods: 20" {
		t.Errorf("EN note = %q", got)
	}
	if got := en.dropReason(export.DropCallPort); got != "callsign and port do not agree" {
		t.Errorf("EN dropReason = %q", got)
	}
	for in, want := range map[string]string{
		"run1: " + analysis.RXSourceText(analysis.RXDecodes, 42): "run1: RX: WSJT-X-Dekodierungen aus der 75auto-Aufzeichnung (42 Dekodierungen in RX-Slots)",
		analysis.RXSourceText(analysis.RXMixed, 7):               "RX: gemischte Quellen. WSJT-X-Dekodierungen in einigen Läufen (7 Dekodierungen in RX-Slots), PSKReporter-Spots in den anderen Läufen",
		analysis.RXSourceText(analysis.RXPSK, 0):                 l.m.rxPSK,
		"75auto decodes not used: no file":                       "75auto-Dekodierungen nicht genutzt: no file",
		"free text":                                              "free text",
		// The quality lines of export.Quality.notes (pinned by export.TestQualityNotes).
		"run1: call changes confirmed: 3, deferred: 1, failed: 0": "run1: Rufzeichenwechsel: 3 bestätigt, 1 verschoben, 0 fehlgeschlagen",
		"halts of 75auto: busy 2, rule 1":                         "Halte von 75auto: busy 2, rule 1",
		"transmitted periods: 40, in odd slots: 20":               "Sendeperioden: 40, davon in ungeraden Perioden: 20",
	} {
		if got := l.note(in); got != want {
			t.Errorf("note(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderLongLabels(t *testing.T) {
	res := fixture()
	res.A.Label = "Vertical with elevated radials at the garden fence"
	res.B.Label = "Fan dipole 80/40 m inverted V at 12 m"
	text := html.UnescapeString(render(t, res, meta))
	// The lower series panel (100 px) and the hour bars cannot hold the full axis
	// title: they get the short one.
	if !strings.Contains(text, ">difference (dB)<") {
		t.Error("no short axis title")
	}
	for _, m := range regexp.MustCompile(`rotate\(-90[^>]*>([^<]*)<`).FindAllStringSubmatch(text, -1) {
		if float64(len([]rune(m[1])))*charW > 276 {
			t.Errorf("axis title %q too long for any panel", m[1])
		}
	}
	// Chart text shortens the names; captions and tooltips keep them in full.
	if !strings.Contains(text, "▲ "+chartName(res.B.Label)+" better") || !strings.HasSuffix(chartName(res.B.Label), "…") {
		t.Errorf("hint does not use the shortened name %q", chartName(res.B.Label))
	}
	if strings.Contains(text, "▲ "+res.B.Label) {
		t.Error("hint carries the full long name")
	}
	if !strings.Contains(text, res.B.Label+" stronger by") {
		t.Error("full name missing from the text")
	}
}

func TestRenderControlAndNames(t *testing.T) {
	res := fixture()
	res.TX.Control, res.RX.Control = true, true
	res.TX.CallMixed, res.RX.CallMixed = false, false
	text := html.UnescapeString(render(t, res, meta))
	for _, want := range []string{"callsign DL9ET/P stronger by 1.4 dB", "▲ callsign DL9ET/P better", "▼ callsign DL9ET better",
		"Control run: the two callsigns used antenna A (vertical)", "control run, the two callsigns on vertical", "blocks between the callsign DL9ET and the callsign DL9ET/P observation"} {
		if !strings.Contains(text, want) {
			t.Errorf("control run: missing %q", want)
		}
	}
	if strings.Contains(text, "fan dipole stronger") || strings.Contains(text, "fan dipole better") {
		t.Error("control run names the antenna B")
	}

	// Unknown calls: gamma and the call-mixed warning fall back to neutral names.
	res = fixture()
	m := meta
	m.Calls = nil
	text = html.UnescapeString(render(t, res, m))
	for _, want := range []string{"Callsign effect (gamma, callsign B minus callsign A): callsign B stronger by 0.3 dB",
		"Callsign A always used vertical and callsign B always used fan dipole"} {
		if !strings.Contains(text, want) {
			t.Errorf("unknown calls: missing %q", want)
		}
	}
}

func TestRenderNoStations(t *testing.T) {
	res := fixture()
	res.TX.Overall = analysis.Estimate{Verdict: analysis.VerdictTooFew}
	text := html.UnescapeString(render(t, res, meta))
	if !strings.Contains(text, "<li>0 stations, 0 pairs</li>") {
		t.Error("no-data sub-line is not just the counts")
	}
	if strings.Contains(text, "stronger at 0 stations") {
		t.Error("no-data sub-line names a stronger antenna")
	}
}

func TestDiffCINoDifference(t *testing.T) {
	nm := analysis.Names{A: "vertical", B: "fan dipole"}
	l := newLoc(LangEN)
	got := l.diffCI(nm, analysis.Estimate{Theta: -0.02, CILo: -1.04, CIHi: 0.9})
	if want := "no difference (95 % CI -1.0 to +0.9 dB, positive = fan dipole stronger)"; got != want {
		t.Errorf("diffCI = %q, want %q", got, want)
	}
	if got := l.diffCI(nm, analysis.Estimate{Theta: -2, CILo: -3, CIHi: -0.04}); got != "vertical stronger by 2.0 dB (95 % CI 0.0 to 3.0 dB)" {
		t.Errorf("diffCI = %q", got)
	}
	if got := diffClass(nm, 0.01); got != "dn" {
		t.Errorf("diffClass(0.01) = %q", got)
	}
}

func TestRenderRXSource(t *testing.T) {
	res := fixture()
	res.RXSource, res.RXDecodes = analysis.RXDecodes, 5120
	res.OffsetHist["rx"] = map[int]int{}
	text := html.UnescapeString(render(t, res, meta))
	if strings.Count(text, "RX: WSJT-X decodes from the 75auto recording (5120 decodes in RX slots)") != 1 {
		t.Error("RX source line missing from the RX verdict box")
	}
	if !strings.Contains(text, "Thus the timing check does not apply to RX.") {
		t.Error("RX timing check does not say why it is empty")
	}
	res.RXSource = analysis.RXPSK
	text = html.UnescapeString(render(t, res, meta))
	if !strings.Contains(text, "RX: PSKReporter spots (each station about once in 20 minutes") {
		t.Error("PSK Reporter RX line missing")
	}
}
