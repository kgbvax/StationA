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
	// Lang is the report language, LangEN or LangDE ("" = English).
	Lang string
	// Other is the relative link to the same report in the other language
	// ("" = no link).
	Other string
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
	Polar, Scatter    template.HTML
	Hours             template.HTML
	Strata            []table
	Coverage          table
	Windows           table
	BestDist          table
	Gap, Offsets      template.HTML
	// captions
	CapMapA, CapMapB, CapMapD, CapPolar, CapScatter, CapHours, CapGap, CapOffsets template.HTML
}

type view struct {
	L                                  *msgs
	Other                              string
	Title, Generated, Calls, Loc, Band string
	Span                               string
	ALabel, BLabel                     string
	// Control: every run is a control run, ALabel and BLabel name the calls and
	// AntA is the antenna both calls ran on.
	Control bool
	AntA    string
	Pooled  bool
	Runs    table
	Defs    template.HTML
	Intro   template.HTML
	Dirs    []dirView
	Series  template.HTML
	CapSer  template.HTML
	Dropped table
	Notes   []string
	Methods []methodView
	Footer  string
	AntCtrl string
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

// names are the display names of one report.
type names struct {
	side  analysis.Names // side A and B: the antennas, in a control run the calls
	ant   analysis.Names // the antennas
	gamma analysis.Names // the call effect: A primary call, B secondary call
	// callA and callB are the calls on side A and B ("" = unknown).
	callA, callB string
	control      bool
}

// antennaName is the label (built-in defaults translated), else "port <port>",
// else def.
func (l loc) antennaName(a analysis.Antenna, def string) string {
	if s := strings.TrimSpace(a.Label); s != "" {
		return l.antLabel(s)
	}
	if p := strings.TrimSpace(a.Port); p != "" {
		return l.m.port + " " + p
	}
	return def
}

// callNames names the two sides by their calls: "callsign DL9ET", else
// "callsign A" and "callsign B".
func (l loc) callNames(a, b string) analysis.Names {
	nm := analysis.Names{A: l.m.callA, B: l.m.callB}
	if c := strings.TrimSpace(a); c != "" {
		nm.A = fmt.Sprintf(l.m.callName, c)
	}
	if c := strings.TrimSpace(b); c != "" {
		nm.B = fmt.Sprintf(l.m.callName, c)
	}
	return nm
}

func namesOf(res analysis.Result, m Meta, l loc) names {
	ns := names{ant: analysis.Names{A: l.antennaName(res.A, "A"), B: l.antennaName(res.B, "B")}, control: res.TX.Control || res.RX.Control}
	if len(m.Calls) == 2 {
		ns.callA, ns.callB = m.Calls[0], m.Calls[1]
	}
	ns.gamma = l.callNames(ns.callA, ns.callB)
	ns.side = ns.ant
	if ns.control {
		ns.side = ns.gamma
	}
	return ns
}

// callMixedText warns that the call and the antenna changed together.
func (ns names) callMixedText(l loc) string {
	ca, cb := ns.callA, ns.callB
	if ca == "" || cb == "" {
		ca, cb = l.m.callA, l.m.callB
	}
	return fmt.Sprintf(l.m.callMixed, upperFirst(ca), ns.ant.A, cb, ns.ant.B)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (l loc) verdictText(nm analysis.Names, e analysis.Estimate) string {
	v := l.verdict(nm, e.Verdict)
	if e.Nominal {
		v += l.m.nominal
	}
	return v
}

// verdictLine is "<stronger> stronger by x.x dB (95 % CI lo to hi dB): <verdict>".
func (l loc) verdictLine(nm analysis.Names, e analysis.Estimate) string {
	if e.Stations == 0 && e.Pairs == 0 {
		return fmt.Sprintf(l.m.against, nm.B, nm.A) + ": " + l.m.noData
	}
	return l.diffCI(nm, e) + ": " + l.verdictText(nm, e)
}

// estRow is one estimate row. nm names the sides of the estimate (the gamma row
// uses the call names).
func (l loc) estRow(nm analysis.Names, name string, e analysis.Estimate) row {
	if e.Stations == 0 && e.Pairs == 0 {
		return row{Class: "v-un", C: []cell{t(name), n("0"), n("0"), n("–"), n("–"), n("–"), n("–"), n("–"), t(l.verdictText(nm, e))}}
	}
	return row{Class: verdictClass(e.Verdict), C: []cell{
		t(name), n(fmt.Sprint(e.Stations)), n(fmt.Sprint(e.Pairs)), n(l.signed(e.Theta, 2)), n(l.ciText(e)),
		n(l.p(e.P)), n(l.p(e.PHolm)), n(fmt.Sprintf("%d / %d", e.Better, e.Worse)), t(l.verdictText(nm, e)),
	}}
}

// estHead is the head of an estimate table. The difference column is B minus A
// and names both antennas; the count column says which antenna each count is for.
func (l loc) estHead(nm analysis.Names) []cell {
	h := heads("", l.m.stations, l.m.pairs, nm.B+" − "+nm.A+" (dB)", l.m.ci95, "p", l.m.pHolm,
		fmt.Sprintf(l.m.betterCounts, nm.B, nm.A), l.m.verdictCol)
	h[len(h)-1].Num = false
	return h
}

func (l loc) strataTable(nm analysis.Names, caption string, ss []analysis.Stratum) table {
	tb := table{Caption: caption, Head: l.estHead(nm), Empty: l.m.noData}
	tb.Head[0] = t(l.m.stratum)
	for _, s := range ss {
		tb.Rows = append(tb.Rows, l.estRow(nm, orDash(l.label(s.Label)), s.Est))
	}
	return tb
}

func (l loc) dirName(d string) string {
	if d == analysis.DirTX {
		return l.m.dirTX
	}
	return l.m.dirRX
}

func buildDir(dr analysis.DirResult, res analysis.Result, m Meta, ns names, opt analysis.Options, l loc) dirView {
	nm := ns.side
	id := dr.Dir
	if id == "" {
		id = "dir"
	}
	dv := dirView{ID: id, Name: l.dirName(dr.Dir)}
	if dr.Dir != analysis.DirTX && dr.Dir != analysis.DirRX {
		dv.Name = strings.ToUpper(dr.Dir)
	}
	dv.Reports = fmt.Sprintf(l.m.reports, nm.A, dr.Reports[analysis.SideA], nm.B, dr.Reports[analysis.SideB])

	// verdict box
	bx := box{Line: l.verdictLine(nm, dr.Overall), Class: verdictClass(dr.Overall.Verdict)}
	if dr.Overall.Stations == 0 && dr.Overall.Pairs == 0 {
		bx.Class = "v-un"
	}
	if dr.Overall.Stations == 0 {
		bx.Sub = append(bx.Sub, fmt.Sprintf(l.m.countsOnly, dr.Overall.Stations, dr.Overall.Pairs))
	} else {
		bx.Sub = append(bx.Sub, fmt.Sprintf(l.m.counts,
			dr.Overall.Stations, dr.Overall.Pairs, l.diff(nm, dr.Overall.Median), upperFirst(nm.B), dr.Overall.Better, nm.A, dr.Overall.Worse, l.num(opt.Practical, 1)))
	}
	if line := l.rxSource(res.RXSource, res.RXDecodes); dr.Dir == analysis.DirRX && line != "" {
		bx.Sub = append(bx.Sub, line)
	}
	if dr.Alpha != nil {
		bx.Sub = append(bx.Sub, l.m.alpha+l.verdictLine(nm, *dr.Alpha))
	}
	if dr.Gamma != nil {
		bx.Sub = append(bx.Sub, l.m.gamma+l.verdictLine(ns.gamma, *dr.Gamma))
	}
	if dr.Strong != nil {
		bx.Sub = append(bx.Sub, fmt.Sprintf(l.m.strongOnly, opt.StrongSNR, l.diffCI(nm, *dr.Strong), dr.Strong.Stations))
	}
	if dr.Control {
		bx.Warn = append(bx.Warn, fmt.Sprintf(l.m.controlWarn, ns.ant.A, nm.B, nm.A))
	}
	if dr.CallMixed {
		bx.Warn = append(bx.Warn, ns.callMixedText(l))
	}
	if dr.DriftFlag {
		bx.Warn = append(bx.Warn, l.m.drift)
	}
	dv.Box = bx

	// estimate variants
	dv.Estimates = table{Caption: fmt.Sprintf(l.m.estCaption, nm.B, nm.A, nm.B), Head: l.estHead(nm), Empty: l.m.noData}
	dv.Estimates.Rows = append(dv.Estimates.Rows, l.estRow(nm, l.m.rowOverall, dr.Overall))
	for _, x := range []struct {
		n  string
		e  *analysis.Estimate
		nm analysis.Names
	}{{l.m.rowAlpha, dr.Alpha, nm}, {l.m.rowGamma, dr.Gamma, ns.gamma},
		{l.m.rowBalanced, dr.Balanced, nm},
		{fmt.Sprintf(l.m.rowStrong, opt.StrongSNR), dr.Strong, nm}} {
		if x.e != nil {
			dv.Estimates.Rows = append(dv.Estimates.Rows, l.estRow(x.nm, x.n, *x.e))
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
	if len(all)+len(sts) == 0 {
		nd := l.noData(l.m.noLocated)
		dv.MapA, dv.MapB, dv.MapD = nd, nd, nd
	} else {
		g := newMapGeo(append(append([]station(nil), all...), sts...), m.Lat, m.Lon)
		dv.MapA = mapSVG(g, onA, m.Lat, m.Lon, "a", nm, l, fmt.Sprintf(l.m.mapLabelA, nm.A, dv.Name))
		dv.MapB = mapSVG(g, onB, m.Lat, m.Lon, "b", nm, l, fmt.Sprintf(l.m.mapLabelB, nm.B, dv.Name))
		dv.MapD = mapSVG(g, sts, m.Lat, m.Lon, "d", nm, l, fmt.Sprintf(l.m.mapLabelD, nm.B, nm.A, dv.Name))
	}
	dv.CapMapA = rich(l.m.capMapA, nm.A, nm.B, len(onA))
	dv.CapMapB = rich(l.m.capMapB, nm.A, nm.B, len(onB))
	dv.CapMapD = rich(l.m.capMapD, nm.A, nm.B, len(sts))
	wire := ""
	if res.Options.HasWire && finite(res.Options.DipoleWireAz) {
		wire = l.m.capWire
	}
	wireAz := l.num(math.Mod(res.Options.DipoleWireAz+360, 360), 0)
	dv.CapPolar = rich(l.m.capPolar+wire, nm.A, nm.B, wireAz)
	dv.CapScatter = rich(l.m.capScatter, nm.A, nm.B)
	dv.CapHours = rich(l.m.capHours, nm.A, nm.B)
	dv.CapGap = rich(l.m.capGap, nm.A, nm.B)
	dv.CapOffsets = rich("%s", l.m.capOffsets)

	vs := fmt.Sprintf(l.m.against, nm.B, nm.A)
	dv.Polar = polarSVG(dr, sts, res.Options, nm, l, fmt.Sprintf(l.m.polarLabel, vs, dv.Name))
	dv.Scatter = scatterSVG(dr, sts, nm, l, fmt.Sprintf(l.m.scatterLabel, vs, dv.Name))
	dv.Hours = barsSVG(dr.Hours, nm, l, fmt.Sprintf(l.m.hoursLabel, vs, dv.Name))

	dv.Strata = []table{
		l.strataTable(nm, l.m.sectors, dr.Sectors),
		l.strataTable(nm, l.m.distBands, dr.Distance),
		l.strataTable(nm, l.m.pathClass, dr.PathClass),
		l.strataTable(nm, l.m.utcHours, dr.Hours),
	}

	// coverage
	c := dr.Coverage
	unit := l.m.perTX
	if dr.Dir == analysis.DirRX {
		unit = l.m.perRX
	}
	cv := table{Caption: fmt.Sprintf(l.m.covCaption, unit), Head: []cell{t(l.m.measure), n(l.m.value)}, Empty: l.m.noData}
	if len(c.Windows) > 0 || c.RateA != 0 || c.RateB != 0 || c.OnlyA != 0 || c.OnlyB != 0 {
		cv.Rows = []row{
			{C: []cell{t(fmt.Sprintf(l.m.rate, nm.A)), n(l.num(c.RateA, 3))}},
			{C: []cell{t(fmt.Sprintf(l.m.rate, nm.B)), n(l.num(c.RateB, 3))}},
			{C: []cell{t(fmt.Sprintf(l.m.ratio, nm.B, nm.A, nm.B)), n(l.num(c.Ratio, 2) + " " + l.interval(l.num(c.RatioCILo, 2), l.num(c.RatioCIHi, 2)))}},
			{C: []cell{t(fmt.Sprintf(l.m.onlyOn, nm.A)), n(fmt.Sprint(c.OnlyA))}},
			{C: []cell{t(fmt.Sprintf(l.m.onlyOn, nm.B)), n(fmt.Sprint(c.OnlyB))}},
			{C: []cell{t(l.m.signTest), n(l.p(c.SignP))}},
			{C: []cell{t(l.m.windows30), n(fmt.Sprint(len(c.Windows)))}},
		}
	}
	dv.Coverage = cv
	wt := table{Caption: l.m.winCaption, Head: heads(l.m.winStart, fmt.Sprintf(l.m.distinct, nm.A), fmt.Sprintf(l.m.distinct, nm.B),
		fmt.Sprintf(l.m.slots, nm.A), fmt.Sprintf(l.m.slots, nm.B)), Empty: l.m.noWindows}
	for i, w := range c.Windows {
		if i >= 48 {
			wt.Rows = append(wt.Rows, row{C: []cell{t(fmt.Sprintf(l.m.moreWindows, len(c.Windows)-48)), n(""), n(""), n(""), n("")}})
			break
		}
		wt.Rows = append(wt.Rows, row{C: []cell{t(l.time(w.Start)), n(fmt.Sprint(w.DistinctA)), n(fmt.Sprint(w.DistinctB)), n(fmt.Sprint(w.SlotsA)), n(fmt.Sprint(w.SlotsB))}})
	}
	dv.Windows = wt
	bd := table{Caption: l.m.bestCaption, Head: heads(l.m.sector, fmt.Sprintf(l.m.maxOf, nm.A), fmt.Sprintf(l.m.maxOf, nm.B),
		fmt.Sprintf(l.m.p90Of, nm.A), fmt.Sprintf(l.m.p90Of, nm.B), fmt.Sprintf(l.m.nOf, nm.A), fmt.Sprintf(l.m.nOf, nm.B)), Empty: l.m.noData}
	for _, s := range c.BestDist {
		km := func(v float64, cnt int) cell {
			if cnt == 0 {
				return n("–")
			}
			return n(l.num(v, 0))
		}
		bd.Rows = append(bd.Rows, row{C: []cell{t(orDash(l.label(s.Sector))), km(s.MaxA, s.CountA), km(s.MaxB, s.CountB), km(s.P90A, s.CountA), km(s.P90B, s.CountB), n(fmt.Sprint(s.CountA)), n(fmt.Sprint(s.CountB))}})
	}
	dv.BestDist = bd

	// gap histogram
	if len(dr.GapHist) == 0 {
		dv.Gap = l.noData(l.m.noPairs)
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
		dv.Gap = countBarsSVG(keys, dr.GapHist, fmt.Sprintf(l.m.gapAxis, nm.A, nm.B), fmt.Sprintf(l.m.gapLabel, dv.Name), l)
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
	dv.Offsets = countBarsSVG(keys, oh, l.m.offsetAxis, fmt.Sprintf(l.m.offsetLabel, dv.Name), l)
	if dr.Dir == analysis.DirRX && res.RXSource == analysis.RXDecodes {
		dv.Offsets = l.noData(l.m.offsetDecodes)
	}
	return dv
}

func mappingText(ns names, m int, l loc) string {
	nm := ns.ant
	switch {
	case ns.control:
		return fmt.Sprintf(l.m.mapControl, nm.A)
	case m > 0:
		return fmt.Sprintf(l.m.mapB, nm.B)
	case m < 0:
		return fmt.Sprintf(l.m.mapA, nm.A)
	}
	return l.m.mapMixed
}

func buildView(res analysis.Result, m Meta) view {
	l := newLoc(m.Lang)
	ns := namesOf(res, m, l)
	nm := ns.side
	a, b := nm.A, nm.B
	opt := withDefaults(res.Options)
	v := view{
		L:         l.m,
		Other:     m.Other,
		Title:     m.Title,
		Generated: l.time(m.Generated),
		Calls:     orDash(strings.Join(m.Calls, ", ")),
		Loc:       orDash(m.Loc),
		Band:      orDash(res.Band),
		ALabel:    a, BLabel: b, Control: ns.control, AntA: ns.ant.A, Pooled: m.Pooled,
		Defs:    landDefs(),
		Methods: l.methodsOf(a, b, opt),
		AntCtrl: fmt.Sprintf(l.m.ControlAnt, ns.ant.A),
	}
	v.Footer = fmt.Sprintf(l.m.Footer, v.Generated)
	if strings.TrimSpace(v.Title) == "" {
		v.Title = l.m.title
	}
	if res.Start.IsZero() && res.End.IsZero() {
		v.Span = l.m.noData
	} else {
		v.Span = fmt.Sprintf(l.m.span, l.time(res.Start), l.time(res.End))
	}
	intro := l.m.intro
	if ns.control {
		intro = l.m.introControl
	}
	v.Intro = rich(intro+l.m.introDiff, a, b, ns.ant.A)
	if m.Pooled || len(res.Runs) > 1 {
		diff := nm.B + " − " + nm.A + " (dB)"
		rt := table{Caption: fmt.Sprintf(l.m.runsCaption, nm.B), Head: []cell{t(l.m.run), t(l.m.start), n("TX " + diff), n(l.m.txStations), n("RX " + diff), n(l.m.rxStations), t(l.m.callMapping)}, Empty: l.m.noRuns}
		for _, r := range res.Runs {
			rt.Rows = append(rt.Rows, row{C: []cell{t(orDash(r.ID)), t(l.time(r.Start)),
				n(l.signed(r.TX.Theta, 1) + " " + l.ciText(r.TX)), n(fmt.Sprint(r.TX.Stations)),
				n(l.signed(r.RX.Theta, 1) + " " + l.ciText(r.RX)), n(fmt.Sprint(r.RX.Stations)), t(mappingText(ns, r.Mapping, l))}})
		}
		v.Runs = rt
	}
	v.Dirs = []dirView{buildDir(res.TX, res, m, ns, opt, l), buildDir(res.RX, res, m, ns, opt, l)}
	if res.TX.Dir == "" {
		v.Dirs[0].ID, v.Dirs[0].Name = analysis.DirTX, l.dirName(analysis.DirTX)
	}
	if res.RX.Dir == "" {
		v.Dirs[1].ID, v.Dirs[1].Name = analysis.DirRX, l.dirName(analysis.DirRX)
	}
	v.Series = seriesSVG(res.Blocks, nm, l, fmt.Sprintf(l.m.seriesLabel, a, b, b, a))
	v.CapSer = rich(l.m.capSeries, a, b)

	dt := table{Caption: l.m.droppedCaption, Head: []cell{t(l.m.direction), t(l.m.reason), n(l.m.reportsCol)}, Empty: l.m.nothingDropped}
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
			dt.Rows = append(dt.Rows, row{C: []cell{t(strings.ToUpper(d)), t(l.dropReason(r)), n(fmt.Sprint(res.Dropped[d][r]))}})
		}
	}
	v.Dropped = dt
	for _, s := range res.Notes {
		v.Notes = append(v.Notes, l.note(s))
	}
	return v
}

var tmpl = template.Must(template.New("report").Parse(tmplSrc))

// Write renders the report in the language m.Lang.
func Write(w io.Writer, res analysis.Result, m Meta) error {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, buildView(res, m)); err != nil {
		return fmt.Errorf("report: %w", err)
	}
	_, err := w.Write(buf.Bytes())
	return err
}
