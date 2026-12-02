// Package report renders an analysis.Result as one self-contained offline HTML file
// (inline CSS and SVG, no scripts, no external references).
//
// Charts are built in Go by a small escaping SVG writer (svg.go, charts.go) and
// inserted into an html/template page (assets/report.html.tmpl). Tooltips are SVG
// <title> elements. The land outline in assets/ne110m_land.json is Natural Earth
// 1:110m land, public domain (see assets/NOTICE); it is drawn once in <defs> and
// reused by every map with <use>.
//
// Sector strata (analysis.Result.TX.Sectors) should carry compass keys N, NE, E,
// SE, S, SW, W, NW (a range "a-b" or a single number is read as degrees). Distance
// strata labels are read as "<500", "500-1500", ">3000" (km).
package report

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"antcompare/internal/analysis"
)

//go:embed assets/report.html.tmpl
var tmplSrc string

//go:embed assets/ne110m_land.json
var landJSON []byte

// Meta is the report header information that is not part of the analysis.
type Meta struct {
	Title     string
	Generated time.Time
	Calls     []string // callsigns used
	Loc       string
	Lat, Lon  float64 // own position, map centre and path origin
	Pooled    bool    // result pools several runs
}

// cell is one table cell.
type cell struct {
	T     string
	Num   bool
	Title string
}

type row struct {
	C     []cell
	Class string
}

type table struct {
	Caption string
	Head    []cell
	Rows    []row
	Empty   string
}

type box struct {
	Line  string
	Class string
	Sub   []string
	Warn  []string
}

type dirView struct {
	ID, Name, Reports string
	Box               box
	Estimates         table
	MapA, MapB, MapD  template.HTML
	// CountA and CountB are the located stations on each map, CountD the paired ones.
	CountA, CountB, CountD int
	Polar, Scatter         template.HTML
	Hours                  template.HTML
	Strata                 []table
	Coverage               table
	Windows                table
	BestDist               table
	Gap, Offsets           template.HTML
}

type view struct {
	Title, Generated, Calls, Loc, Band, Span string
	ALabel, BLabel                           string
	Pooled                                   bool
	Runs                                     table
	Defs                                     template.HTML
	Dirs                                     []dirView
	Series                                   template.HTML
	Dropped                                  table
	Notes                                    []string
	Opt                                      analysis.Options
	HasWire                                  bool
	WireAz                                   string
	TXGapMin                                 string
}

func t(s string) cell { return cell{T: s} }
func n(s string) cell { return cell{T: s, Num: true} }
func heads(s ...string) []cell {
	var out []cell
	for i, h := range s {
		out = append(out, cell{T: h, Num: i > 0})
	}
	return out
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "–"
	}
	return s
}

func withDefaults(o analysis.Options) analysis.Options {
	def := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	def(&o.Bootstrap, 2000)
	def(&o.BootstrapStr, 1000)
	def(&o.MaxGapTX, 3)
	def(&o.MaxGapRX, 1)
	if o.MaxGapTXTime == 0 {
		o.MaxGapTXTime = 6 * time.Minute
	}
	def(&o.MinStations, 15)
	def(&o.MinStratumSta, 8)
	def(&o.MinStratumPrs, 12)
	def(&o.StrongSNR, -20)
	if o.Practical == 0 {
		o.Practical = 0.5
	}
	if o.Equivalence == 0 {
		o.Equivalence = 1
	}
	return o
}

func verdictClass(v string) string {
	switch v {
	case analysis.VerdictBBetter:
		return "v-b"
	case analysis.VerdictABetter:
		return "v-a"
	case analysis.VerdictEqual:
		return "v-eq"
	}
	return "v-un"
}

func label(l, port, def string) string {
	if strings.TrimSpace(l) != "" {
		return l
	}
	if port != "" {
		return "port " + port
	}
	return def
}

func fmtTime(tm time.Time) string {
	if tm.IsZero() {
		return "–"
	}
	return tm.UTC().Format("2006-01-02 15:04 UTC")
}

func ciText(e analysis.Estimate) string {
	return "[" + fsigned(e.CILo, 1) + ", " + fsigned(e.CIHi, 1) + "]"
}

func verdictText(e analysis.Estimate) string {
	v := e.Verdict
	if v == "" {
		v = analysis.VerdictTooFew
	}
	if e.Nominal {
		v += " (nominal)"
	}
	return v
}

// verdictLine is "<B label> vs <A label>: +x.x dB [lo, hi], <verdict>".
func verdictLine(a, b string, e analysis.Estimate) string {
	if e.Stations == 0 && e.Pairs == 0 {
		return b + " vs " + a + ": no data"
	}
	return fmt.Sprintf("%s vs %s: %s dB %s, %s", b, a, fsigned(e.Theta, 1), ciText(e), verdictText(e))
}

func estRow(name string, e analysis.Estimate) row {
	if e.Stations == 0 && e.Pairs == 0 {
		return row{Class: "v-un", C: []cell{t(name), n("0"), n("0"), n("–"), n("–"), n("–"), n("–"), n("–"), t(verdictText(e))}}
	}
	return row{Class: verdictClass(e.Verdict), C: []cell{
		t(name), n(fmt.Sprint(e.Stations)), n(fmt.Sprint(e.Pairs)), n(fsigned(e.Theta, 2)), n(ciText(e)),
		n(fp(e.P)), n(fp(e.PHolm)), n(fmt.Sprintf("%d / %d", e.Better, e.Worse)), t(verdictText(e)),
	}}
}

var estHead = func() []cell {
	h := heads("", "stations", "pairs", "B−A (dB)", "95 % CI", "p", "p Holm", "B better / worse", "verdict")
	h[len(h)-1].Num = false
	return h
}()

func strataTable(caption string, ss []analysis.Stratum) table {
	tb := table{Caption: caption, Head: estHead, Empty: "no data"}
	tb.Head = append([]cell(nil), estHead...)
	tb.Head[0] = t("stratum")
	for _, s := range ss {
		tb.Rows = append(tb.Rows, estRow(orDash(s.Label), s.Est))
	}
	return tb
}

func dirName(d string) string {
	if d == analysis.DirTX {
		return "TX: stations that heard me"
	}
	return "RX: stations that I heard"
}

func buildDir(dr analysis.DirResult, res analysis.Result, m Meta, a, b string, opt analysis.Options) dirView {
	id := dr.Dir
	if id == "" {
		id = "dir"
	}
	dv := dirView{ID: id, Name: dirName(dr.Dir)}
	if dr.Dir != analysis.DirTX && dr.Dir != analysis.DirRX {
		dv.Name = strings.ToUpper(dr.Dir)
	}
	dv.Reports = fmt.Sprintf("reports: A %d, B %d", dr.Reports[analysis.SideA], dr.Reports[analysis.SideB])

	// verdict box
	bx := box{Line: verdictLine(a, b, dr.Overall), Class: verdictClass(dr.Overall.Verdict)}
	if dr.Overall.Stations == 0 && dr.Overall.Pairs == 0 {
		bx.Class = "v-un"
	}
	bx.Sub = append(bx.Sub, fmt.Sprintf("%d stations, %d pairs; median of station means %s dB; B better at %d stations, worse at %d (by more than %s dB)",
		dr.Overall.Stations, dr.Overall.Pairs, fsigned(dr.Overall.Median, 1), dr.Overall.Better, dr.Overall.Worse, fnum(opt.Practical, 1)))
	if dr.Alpha != nil {
		bx.Sub = append(bx.Sub, "Antenna effect (alpha, call effect removed): "+verdictLine(a, b, *dr.Alpha))
	}
	if dr.Gamma != nil {
		bx.Sub = append(bx.Sub, "Call effect (gamma, secondary call minus primary call): "+fsigned(dr.Gamma.Theta, 1)+" dB "+ciText(*dr.Gamma)+", "+verdictText(*dr.Gamma))
	}
	if dr.Strong != nil {
		bx.Sub = append(bx.Sub, fmt.Sprintf("Strong signals only (both SNR >= %d dB): %s dB %s, %d stations", opt.StrongSNR, fsigned(dr.Strong.Theta, 1), ciText(*dr.Strong), dr.Strong.Stations))
	}
	if dr.Control {
		bx.Warn = append(bx.Warn, "Control run: both calls ran on antenna A, so B minus A is the effect of the callsign itself, not of an antenna.")
	}
	if dr.CallMixed {
		bx.Warn = append(bx.Warn, "Call A always ran on antenna A and call B on antenna B, so the overall figure includes any effect of the callsign itself. A control run (-control calls) measures that effect.")
	}
	if dr.DriftFlag {
		bx.Warn = append(bx.Warn, "Drift: the order-balanced estimate differs from the overall one, so conditions changed between neighbouring blocks. Treat the result with care.")
	}
	dv.Box = bx

	// estimate variants
	dv.Estimates = table{Caption: "Estimates (B − A)", Head: estHead, Empty: "no data"}
	dv.Estimates.Rows = append(dv.Estimates.Rows, estRow("overall", dr.Overall))
	for _, x := range []struct {
		n string
		e *analysis.Estimate
	}{{"antenna effect (alpha)", dr.Alpha}, {"call effect (gamma)", dr.Gamma}, {"order-balanced, gap 1 (drift check)", dr.Balanced},
		{fmt.Sprintf("strong signals (both >= %d dB)", opt.StrongSNR), dr.Strong}} {
		if x.e != nil {
			dv.Estimates.Rows = append(dv.Estimates.Rows, estRow(x.n, *x.e))
		}
	}

	// charts
	sts := stationsOf(dr.Pairs, m.Lat, m.Lon)
	all := allStationsOf(dr.Stations, m.Lat, m.Lon)
	var onA, onB []station
	for _, s := range all {
		if s.na > 0 {
			onA = append(onA, s)
		}
		if s.nb > 0 {
			onB = append(onB, s)
		}
	}
	dv.CountA, dv.CountB, dv.CountD = len(onA), len(onB), len(sts)
	if len(all)+len(sts) == 0 {
		nd := noData("no located stations")
		dv.MapA, dv.MapB, dv.MapD = nd, nd, nd
	} else {
		g := newMapGeo(append(append([]station(nil), all...), sts...), m.Lat, m.Lon)
		dv.MapA = mapSVG(g, onA, m.Lat, m.Lon, "a", "Map of stations coloured by SNR on antenna A, "+dv.Name)
		dv.MapB = mapSVG(g, onB, m.Lat, m.Lon, "b", "Map of stations coloured by SNR on antenna B, "+dv.Name)
		dv.MapD = mapSVG(g, sts, m.Lat, m.Lon, "d", "Map of stations coloured by B minus A, "+dv.Name)
	}
	dv.Polar = polarSVG(dr, sts, res.Options, "Polar plot of B minus A by sector, "+dv.Name)
	dv.Scatter = scatterSVG(dr, sts, "B minus A against distance, "+dv.Name)
	dv.Hours = barsSVG(dr.Hours, "B minus A by UTC hour, "+dv.Name)

	dv.Strata = []table{
		strataTable("Sectors (azimuth from the own station)", dr.Sectors),
		strataTable("Distance bands", dr.Distance),
		strataTable("Path class (sun at both ends)", dr.PathClass),
		strataTable("UTC hours", dr.Hours),
	}

	// coverage
	c := dr.Coverage
	unit := "per TX slot"
	if dr.Dir == analysis.DirRX {
		unit = "per RX slot"
	}
	cv := table{Caption: "Coverage (distinct stations, " + unit + ")", Head: []cell{t("measure"), n("value")}, Empty: "no data"}
	if len(c.Windows) > 0 || c.RateA != 0 || c.RateB != 0 || c.OnlyA != 0 || c.OnlyB != 0 {
		cv.Rows = []row{
			{C: []cell{t("rate A"), n(fnum(c.RateA, 3))}},
			{C: []cell{t("rate B"), n(fnum(c.RateB, 3))}},
			{C: []cell{t("ratio B / A"), n(fnum(c.Ratio, 2) + " [" + fnum(c.RatioCILo, 2) + ", " + fnum(c.RatioCIHi, 2) + "]")}},
			{C: []cell{t("stations on A only (within a window)"), n(fmt.Sprint(c.OnlyA))}},
			{C: []cell{t("stations on B only (within a window)"), n(fmt.Sprint(c.OnlyB))}},
			{C: []cell{t("sign test p"), n(fp(c.SignP))}},
			{C: []cell{t("30-minute windows"), n(fmt.Sprint(len(c.Windows)))}},
		}
	}
	dv.Coverage = cv
	wt := table{Caption: "Coverage windows", Head: heads("window start", "distinct A", "distinct B", "slots A", "slots B"), Empty: "no windows"}
	for i, w := range c.Windows {
		if i >= 48 {
			wt.Rows = append(wt.Rows, row{C: []cell{t(fmt.Sprintf("… %d more windows", len(c.Windows)-48)), n(""), n(""), n(""), n("")}})
			break
		}
		wt.Rows = append(wt.Rows, row{C: []cell{t(fmtTime(w.Start)), n(fmt.Sprint(w.DistinctA)), n(fmt.Sprint(w.DistinctB)), n(fmt.Sprint(w.SlotsA)), n(fmt.Sprint(w.SlotsB))}})
	}
	dv.Windows = wt
	bd := table{Caption: "Best distance per sector (km)", Head: heads("sector", "max A", "max B", "90th pct A", "90th pct B", "n A", "n B"), Empty: "no data"}
	for _, s := range c.BestDist {
		km := func(v float64, cnt int) cell {
			if cnt == 0 {
				return n("–")
			}
			return n(fnum(v, 0))
		}
		bd.Rows = append(bd.Rows, row{C: []cell{t(orDash(s.Sector)), km(s.MaxA, s.CountA), km(s.MaxB, s.CountB), km(s.P90A, s.CountA), km(s.P90B, s.CountB), n(fmt.Sprint(s.CountA)), n(fmt.Sprint(s.CountB))}})
	}
	dv.BestDist = bd

	// gap histogram
	if len(dr.GapHist) == 0 {
		dv.Gap = noData("no pairs")
	} else {
		var keys []int
		for k := range dr.GapHist {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		lo, hi := keys[0], keys[len(keys)-1]
		keys = keys[:0]
		for k := lo; k <= hi; k++ {
			keys = append(keys, k)
		}
		dv.Gap = countBarsSVG(keys, dr.GapHist, "block gap between the A and B observation", "Pair gap histogram, "+dv.Name)
	}
	// offsets
	oh := res.OffsetHist[dr.Dir]
	lo, hi := -2, 20
	for k := range oh {
		lo, hi = min(lo, k), max(hi, k)
	}
	var keys []int
	for k := lo; k <= hi; k++ {
		keys = append(keys, k)
	}
	dv.Offsets = countBarsSVG(keys, oh, "report time stamp, whole seconds after slot start", "Timing offset histogram, "+dv.Name)
	return dv
}

func mappingText(m int) string {
	switch {
	case m > 0:
		return "B carried the secondary call"
	case m < 0:
		return "A carried the secondary call"
	}
	return "one call or mixed"
}

func buildView(res analysis.Result, m Meta) view {
	a := label(res.A.Label, res.A.Port, "A")
	b := label(res.B.Label, res.B.Port, "B")
	opt := withDefaults(res.Options)
	v := view{
		Title:     m.Title,
		Generated: fmtTime(m.Generated),
		Calls:     orDash(strings.Join(m.Calls, ", ")),
		Loc:       orDash(m.Loc),
		Band:      orDash(res.Band),
		ALabel:    a, BLabel: b, Pooled: m.Pooled, Opt: opt, TXGapMin: fnum(opt.MaxGapTXTime.Minutes(), 0),
		Defs: landDefs(),
	}
	if strings.TrimSpace(v.Title) == "" {
		v.Title = "Antenna comparison"
	}
	if res.Start.IsZero() && res.End.IsZero() {
		v.Span = "no data"
	} else {
		v.Span = fmtTime(res.Start) + " to " + fmtTime(res.End)
	}
	v.HasWire = res.Options.HasWire && finite(res.Options.DipoleWireAz)
	if v.HasWire {
		v.WireAz = fnum(math.Mod(res.Options.DipoleWireAz+360, 360), 0)
	}
	if m.Pooled || len(res.Runs) > 1 {
		rt := table{Caption: "Pooled runs", Head: []cell{t("run"), t("start"), n("TX B−A (dB)"), n("TX stations"), n("RX B−A (dB)"), n("RX stations"), t("call mapping")}, Empty: "no runs"}
		for _, r := range res.Runs {
			rt.Rows = append(rt.Rows, row{C: []cell{t(orDash(r.ID)), t(fmtTime(r.Start)),
				n(fsigned(r.TX.Theta, 1) + " " + ciText(r.TX)), n(fmt.Sprint(r.TX.Stations)),
				n(fsigned(r.RX.Theta, 1) + " " + ciText(r.RX)), n(fmt.Sprint(r.RX.Stations)), t(mappingText(r.Mapping))}})
		}
		v.Runs = rt
	}
	v.Dirs = []dirView{buildDir(res.TX, res, m, a, b, opt), buildDir(res.RX, res, m, a, b, opt)}
	if res.TX.Dir == "" {
		v.Dirs[0].ID, v.Dirs[0].Name = analysis.DirTX, dirName(analysis.DirTX)
	}
	if res.RX.Dir == "" {
		v.Dirs[1].ID, v.Dirs[1].Name = analysis.DirRX, dirName(analysis.DirRX)
	}
	v.Series = seriesSVG(res.Blocks, "Per block mean SNR and mean B minus A over time")

	dt := table{Caption: "Dropped reports", Head: []cell{t("direction"), t("reason"), n("reports")}, Empty: "nothing was dropped"}
	var dirs []string
	for d := range res.Dropped {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		var rs []string
		for r := range res.Dropped[d] {
			rs = append(rs, r)
		}
		sort.Strings(rs)
		for _, r := range rs {
			dt.Rows = append(dt.Rows, row{C: []cell{t(strings.ToUpper(d)), t(r), n(fmt.Sprint(res.Dropped[d][r]))}})
		}
	}
	v.Dropped = dt
	v.Notes = res.Notes
	return v
}

var tmpl = template.Must(template.New("report").Parse(tmplSrc))

// Write renders the report.
func Write(w io.Writer, res analysis.Result, m Meta) error {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, buildView(res, m)); err != nil {
		return fmt.Errorf("report: %w", err)
	}
	_, err := w.Write(buf.Bytes())
	return err
}
