package report

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"antcompare/internal/analysis"
)

// ---------------------------------------------------------------- land

var (
	landOnce sync.Once
	landPath string
)

// landDefs returns a hidden <svg> holding the Natural Earth land outline once.
// Maps reuse it with <use href="#land">; the path is in (lon, -lat) units.
func landDefs() template.HTML {
	landOnce.Do(func() {
		var rings [][]float64
		if err := json.Unmarshal(landJSON, &rings); err != nil {
			return
		}
		var b strings.Builder
		for _, r := range rings {
			for i := 0; i+1 < len(r); i += 2 {
				if i == 0 {
					b.WriteString("M")
				} else {
					b.WriteString("L")
				}
				b.WriteString(strconv.FormatFloat(r[i], 'f', -1, 64))
				b.WriteByte(' ')
				b.WriteString(strconv.FormatFloat(-r[i+1], 'f', -1, 64))
			}
			b.WriteString("Z")
		}
		landPath = b.String()
	})
	d := &svgDoc{}
	d.b.WriteString(`<svg class="defs" width="0" height="0" aria-hidden="true"><defs>`)
	d.path(landPath, "land", "", "id", "land")
	d.b.WriteString(`</defs></svg>`)
	return template.HTML(d.b.String())
}

// ---------------------------------------------------------------- stations

// station is one counterpart, averaged over its pairs.
type station struct {
	call      string
	dist, az  float64
	ya, yb, d float64
	lat, lon  float64
	pairs     int
	na, nb    int // reports per side (allStationsOf only)
}

// allStationsOf places every located station from its distance and azimuth;
// ya and yb are the mean SNR over all reports on that side.
func allStationsOf(sps []analysis.StationPoint, ownLat, ownLon float64) []station {
	out := make([]station, 0, len(sps))
	for _, p := range sps {
		if !finite(p.DistKm, p.AzDeg, p.SNRA, p.SNRB) || p.NA+p.NB == 0 {
			continue
		}
		s := station{call: p.Station, dist: p.DistKm, az: p.AzDeg, ya: p.SNRA, yb: p.SNRB, na: p.NA, nb: p.NB}
		s.lat, s.lon = destination(ownLat, ownLon, s.az, s.dist)
		out = append(out, s)
	}
	return out
}

// stationsOf averages the located pairs per counterpart, in call order.
func stationsOf(pairs []analysis.Pair, ownLat, ownLon float64) []station {
	m := map[string]*station{}
	var order []string
	for _, p := range pairs {
		if !p.HasLoc || !finite(p.DistKm, p.AzDeg, p.Delta) {
			continue
		}
		s := m[p.Station]
		if s == nil {
			s = &station{call: p.Station, dist: p.DistKm, az: p.AzDeg}
			m[p.Station] = s
			order = append(order, p.Station)
		}
		s.ya += p.YA
		s.yb += p.YB
		s.d += p.Delta
		s.pairs++
	}
	sort.Strings(order)
	out := make([]station, 0, len(order))
	for _, k := range order {
		s := m[k]
		n := float64(s.pairs)
		s.ya, s.yb, s.d = s.ya/n, s.yb/n, s.d/n
		s.lat, s.lon = destination(ownLat, ownLon, s.az, s.dist)
		out = append(out, *s)
	}
	return out
}

func finite(vs ...float64) bool {
	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// destination is the point at distance km and azimuth az (degrees) from lat, lon.
func destination(lat, lon, az, km float64) (float64, float64) {
	const re = 6371.0
	d := km / re
	t := az * math.Pi / 180
	p1 := lat * math.Pi / 180
	l1 := lon * math.Pi / 180
	p2 := math.Asin(math.Sin(p1)*math.Cos(d) + math.Cos(p1)*math.Sin(d)*math.Cos(t))
	l2 := l1 + math.Atan2(math.Sin(t)*math.Sin(d)*math.Cos(p1), math.Cos(d)-math.Sin(p1)*math.Sin(p2))
	lo := math.Mod(l2*180/math.Pi+540, 360) - 180
	return p2 * 180 / math.Pi, lo
}

// ---------------------------------------------------------------- maps

type mapGeo struct {
	lon0, lat1, k, w, h float64
	lonSpan, latSpan    float64
}

func (g mapGeo) px(lon float64) float64 { return (lon - g.lon0) * g.k }
func (g mapGeo) py(lat float64) float64 { return (g.lat1 - lat) * g.k }

// newMapGeo crops to the bounding box of the stations and the own position.
func newMapGeo(sts []station, ownLat, ownLon float64) mapGeo {
	const W = 440.0
	loLon, hiLon, loLat, hiLat := ownLon, ownLon, ownLat, ownLat
	for _, s := range sts {
		loLon, hiLon = math.Min(loLon, s.lon), math.Max(hiLon, s.lon)
		loLat, hiLat = math.Min(loLat, s.lat), math.Max(hiLat, s.lat)
	}
	cLon, cLat := (loLon+hiLon)/2, (loLat+hiLat)/2
	lonSpan := math.Max((hiLon-loLon)*1.2+4, 40)
	latSpan := math.Max((hiLat-loLat)*1.2+4, 15)
	k := W / lonSpan
	h := latSpan * k
	switch {
	case h > 380:
		k = 380 / latSpan
		lonSpan = W / k
		h = 380
	case h < 170:
		latSpan = 170 / k
		h = 170
	}
	return mapGeo{lon0: cLon - lonSpan/2, lat1: cLat + latSpan/2, k: k, w: W, h: h, lonSpan: lonSpan, latSpan: latSpan}
}

func snrOpacity(v float64) float64 { return 0.25 + 0.75*clampf((v+26)/30, 0, 1) }

// mapSVG draws one map panel. kind is "a", "b" (dots by that side's SNR) or "d"
// (dots by delta, diverging, clamped to +-10 dB).
func mapSVG(g mapGeo, sts []station, ownLat, ownLon float64, kind string, nm analysis.Names, l loc, label string) template.HTML {
	d := newSVG(g.w, g.h, label)
	d.rect(0, 0, g.w, g.h, "frame", "")
	d.open("g", "transform", fmt.Sprintf("scale(%s) translate(%s %s)", num(g.k), num(-g.lon0), num(g.lat1)))
	d.el("use", "", "href", "#land")
	d.close("g")
	// graticule
	step := 10.0
	for _, c := range []float64{5, 10, 20, 30, 45} {
		step = c
		if g.lonSpan/c <= 7 {
			break
		}
	}
	for lon := math.Ceil(g.lon0/step) * step; lon < g.lon0+g.lonSpan; lon += step {
		x := g.px(lon)
		d.line(x, 0, x, g.h, "grid")
		d.text(x+2, g.h-3, "start", "tick", l.lonLabel(lon))
	}
	for lat := math.Ceil((g.lat1-g.latSpan)/step) * step; lat < g.lat1; lat += step {
		y := g.py(lat)
		d.line(0, y, g.w, y, "grid")
		d.text(3, y-2, "start", "tick", l.latLabel(lat))
	}
	sorted := append([]station(nil), sts...)
	if kind == "d" {
		sort.SliceStable(sorted, func(i, j int) bool { return math.Abs(sorted[i].d) < math.Abs(sorted[j].d) })
	}
	for _, s := range sorted {
		x, y := g.px(s.lon), g.py(s.lat)
		tip := fmt.Sprintf(l.m.mapTip, s.call, l.num(s.dist, 0), l.num(s.az, 0))
		switch kind {
		case "a":
			d.circle(x, y, 3.5, "pa ring", tip+fmt.Sprintf(l.m.mapSNR, l.num(s.ya, 1)), "fill-opacity", num(snrOpacity(s.ya)))
		case "b":
			d.circle(x, y, 3.5, "pb ring", tip+fmt.Sprintf(l.m.mapSNR, l.num(s.yb, 1)), "fill-opacity", num(snrOpacity(s.yb)))
		default:
			op := 0.2 + 0.8*clampf(math.Abs(s.d)/10, 0, 1)
			d.circle(x, y, 3.5, diffClass(nm, s.d)+" ring", tip+", "+l.diff(nm, s.d), "fill-opacity", num(op))
		}
	}
	ox, oy := g.px(ownLon), g.py(ownLat)
	d.path(fmt.Sprintf("M%s %sL%s %sL%s %sL%s %sZ", num(ox), num(oy-7), num(ox+6), num(oy), num(ox), num(oy+7), num(ox-6), num(oy)),
		"own", l.m.ownStation)
	return d.finish()
}

func (l loc) lonLabel(v float64) string {
	if v > 180 {
		v -= 360
	}
	if v < -180 {
		v += 360
	}
	switch {
	case v < 0:
		return l.tick(-v) + l.m.lonW
	case v > 0:
		return l.tick(v) + l.m.lonE
	}
	return "0°"
}

func (l loc) latLabel(v float64) string {
	switch {
	case v < 0:
		return l.tick(-v) + l.m.latS
	case v > 0:
		return l.tick(v) + l.m.latN
	}
	return "0°"
}

// ---------------------------------------------------------------- polar

var compass = map[string]float64{"N": 0, "NE": 45, "E": 90, "SE": 135, "S": 180, "SW": 225, "W": 270, "NW": 315}

var numRe = regexp.MustCompile(`\d+(?:\.\d+)?`)

// sectorCentre returns the centre azimuth of a sector stratum. The key (or label)
// is a compass name N, NE, ... NW, a range "a-b" (centre = middle) or one number
// (centre). Unparseable keys fall back to idx*45.
func sectorCentre(s analysis.Stratum, idx int) float64 {
	for _, k := range []string{s.Key, s.Label} {
		u := strings.ToUpper(strings.TrimSpace(k))
		if az, ok := compass[u]; ok {
			return az
		}
		if f := strings.Fields(u); len(f) > 0 {
			if az, ok := compass[strings.Trim(f[0], "(),:")]; ok {
				return az
			}
		}
	}
	for _, k := range []string{s.Key, s.Label} {
		n := numRe.FindAllString(k, -1)
		switch {
		case len(n) >= 2:
			a, _ := strconv.ParseFloat(n[0], 64)
			b, _ := strconv.ParseFloat(n[1], 64)
			if b < a {
				b += 360
			}
			return math.Mod((a+b)/2, 360)
		case len(n) == 1:
			a, _ := strconv.ParseFloat(n[0], 64)
			return math.Mod(a, 360)
		}
	}
	return float64(idx%8) * 45
}

// polarSVG draws delta by sector as wedges around a zero ring (outside = B better).
func polarSVG(dr analysis.DirResult, sts []station, o analysis.Options, nm analysis.Names, l loc, label string) template.HTML {
	usable := false
	maxAbs := 0.0
	for _, s := range dr.Sectors {
		if s.Est.Stations > 0 {
			usable = true
			maxAbs = math.Max(maxAbs, math.Max(math.Abs(s.Est.Theta), math.Max(math.Abs(s.Est.CILo), math.Abs(s.Est.CIHi))))
		}
	}
	if !usable {
		return l.noData(l.m.noSector)
	}
	lim := niceLim(maxAbs)
	const size, cx, cy, R = 380.0, 190.0, 190.0, 140.0
	r0 := R / 2
	rr := func(v float64) float64 { return r0 + clampf(v, -lim, lim)/lim*r0 }
	pt := func(az, r float64) (float64, float64) {
		a := az * math.Pi / 180
		return cx + r*math.Sin(a), cy - r*math.Cos(a)
	}
	d := newSVG(size, size, label)
	for i := 1; i <= 4; i++ {
		cls := "grid"
		if i == 2 {
			cls = "zero"
		}
		d.circle(cx, cy, R*float64(i)/4, cls, "")
	}
	for _, f := range []float64{-1, -0.5, 0, 0.5, 1} {
		if f == -1 {
			continue
		}
		x, y := pt(22.5, rr(f*lim))
		d.text(x+2, y, "start", "tick", l.signed(f*lim, 1))
	}
	for i, n := range l.m.cardinals {
		x, y := pt(float64(i)*90, R+12)
		d.text(x, y+3.5, "middle", "lbl", n)
	}
	for az := 0.0; az < 360; az += 45 {
		x, y := pt(az, R)
		d.line(cx, cy, x, y, "grid")
	}
	if o.HasWire && finite(o.DipoleWireAz) {
		for _, a := range []float64{o.DipoleWireAz, o.DipoleWireAz + 180} {
			x, y := pt(a, R)
			d.line(cx, cy, x, y, "wire")
		}
		for _, a := range []float64{o.DipoleWireAz + 90, o.DipoleWireAz - 90} {
			x, y := pt(a, R)
			d.line(cx, cy, x, y, "broad")
		}
		d.line(6, 12, 30, 12, "wire")
		d.text(34, 15, "start", "tick", fmt.Sprintf(l.m.wireAxis, l.num(math.Mod(o.DipoleWireAz+360, 360), 0), l.num(math.Mod(o.DipoleWireAz+180+360, 360), 0)))
		d.line(6, 26, 30, 26, "broad")
		d.text(34, 29, "start", "tick", l.m.broadside)
	}
	const hw = 18.0
	for i, s := range dr.Sectors {
		if s.Est.Stations == 0 {
			continue
		}
		c := sectorCentre(s, i)
		ra := rr(s.Est.Theta)
		cls := diffClass(nm, s.Est.Theta)
		op := "0.85"
		if s.Est.Verdict == analysis.VerdictTooFew {
			op = "0.35"
		}
		tip := fmt.Sprintf(l.m.sectorTip, l.label(s.Label), l.diffCI(nm, s.Est), s.Est.Stations, s.Est.Pairs, l.verdict(nm, s.Est.Verdict))
		x1, y1 := pt(c-hw, r0)
		x2, y2 := pt(c+hw, r0)
		x3, y3 := pt(c+hw, ra)
		x4, y4 := pt(c-hw, ra)
		d.path(fmt.Sprintf("M%s %sA%s %s 0 0 1 %s %sL%s %sA%s %s 0 0 0 %s %sZ",
			num(x1), num(y1), num(r0), num(r0), num(x2), num(y2), num(x3), num(y3), num(ra), num(ra), num(x4), num(y4)),
			cls+" ring", tip, "fill-opacity", op)
		lx, ly := pt(c, rr(s.Est.CILo))
		hx, hy := pt(c, rr(s.Est.CIHi))
		d.line(lx, ly, hx, hy, "ci")
		for _, p := range [][2]float64{{lx, ly}, {hx, hy}} {
			a := (c + 90) * math.Pi / 180
			d.line(p[0]-3*math.Sin(a), p[1]+3*math.Cos(a), p[0]+3*math.Sin(a), p[1]-3*math.Cos(a), "ci")
		}
	}
	// single stations last, outlined, so that a wedge of the same colour does not
	// hide them
	for _, s := range sts {
		x, y := pt(s.az, rr(s.d))
		d.circle(x, y, 2.2, diffClass(nm, s.d)+" ring", fmt.Sprintf(l.m.polarTip, s.call, l.num(s.az, 0), l.diff(nm, s.d)), "fill-opacity", "0.6")
	}
	d.text(6, size-20, "start", "tick hint-b", fmt.Sprintf(l.m.outward, chartName(nm.B)))
	d.text(6, size-7, "start", "tick hint-a", fmt.Sprintf(l.m.inward, chartName(nm.A)))
	return d.finish()
}

// ---------------------------------------------------------------- distance scatter

// bandRange reads the km range of a distance stratum from its label or key:
// "<500", "500-1500", ">3000".
func bandRange(s analysis.Stratum) (lo, hi float64, ok bool) {
	for _, k := range []string{s.Label, s.Key} {
		n := numRe.FindAllString(k, -1)
		t := strings.TrimSpace(k)
		switch {
		case len(n) >= 2:
			lo, _ = strconv.ParseFloat(n[0], 64)
			hi, _ = strconv.ParseFloat(n[1], 64)
			return lo, hi, hi > lo
		case len(n) == 1:
			v, _ := strconv.ParseFloat(n[0], 64)
			switch {
			case strings.HasPrefix(t, "<") || strings.HasPrefix(t, "≤"):
				return 100, v, v > 100
			case strings.HasPrefix(t, ">") || strings.HasPrefix(t, "≥"):
				return v, 20000, v < 20000
			}
		}
	}
	return 0, 0, false
}

func scatterSVG(dr analysis.DirResult, sts []station, nm analysis.Names, l loc, label string) template.HTML {
	var pts []station
	for _, s := range sts {
		if s.dist > 0 {
			pts = append(pts, s)
		}
	}
	type band struct {
		lo, hi float64
		s      analysis.Stratum
	}
	var bands []band
	maxAbs := 0.0
	for _, s := range dr.Distance {
		if lo, hi, ok := bandRange(s); ok && s.Est.Stations > 0 {
			bands = append(bands, band{lo, hi, s})
			maxAbs = math.Max(maxAbs, math.Max(math.Abs(s.Est.CILo), math.Abs(s.Est.CIHi)))
		}
	}
	if len(pts) == 0 && len(bands) == 0 {
		return l.noData(l.m.noLocated)
	}
	for _, s := range pts {
		maxAbs = math.Max(maxAbs, math.Abs(s.d))
	}
	lim := niceLim(maxAbs)
	const w, h, ml, mr, mt, mb = 480.0, 320.0, 44.0, 22.0, 10.0, 34.0
	const dlo, dhi = 100.0, 20000.0
	xs := lin(math.Log10(dlo), math.Log10(dhi), ml, w-mr)
	ys := lin(-lim, lim, h-mb, mt)
	X := func(km float64) float64 { return xs(math.Log10(clampf(km, dlo, dhi))) }
	d := newSVG(w, h, label)
	for _, v := range []float64{-lim, -lim / 2, 0, lim / 2, lim} {
		cls := "grid"
		if v == 0 {
			cls = "zero"
		}
		d.line(ml, ys(v), w-mr, ys(v), cls)
		d.text(ml-5, ys(v)+3.5, "end", "tick", l.tick(v))
	}
	for _, v := range []float64{100, 300, 1000, 3000, 10000, 20000} {
		d.line(X(v), mt, X(v), h-mb, "grid")
		d.text(X(v), h-mb+13, "middle", "tick", l.tick(v))
	}
	d.text((ml+w-mr)/2, h-4, "middle", "tick", l.m.distAxis)
	d.vtext(12, (mt+h-mb)/2, axisTitle(nm, l, h-mb-mt))
	dirHints(d, nm, l, ml+4, mt, h-mb)
	for _, s := range pts {
		d.circle(X(s.dist), ys(clampf(s.d, -lim, lim)), 3.5, diffClass(nm, s.d), fmt.Sprintf(l.m.scatterTip, s.call, l.num(s.dist, 0), l.diff(nm, s.d)), "fill-opacity", "0.55")
	}
	for _, b := range bands {
		e := b.s.Est
		x0, x1 := X(b.lo), X(b.hi)
		xm := (x0 + x1) / 2
		tip := fmt.Sprintf(l.m.bandTip, l.label(b.s.Label), l.diffCI(nm, e), e.Stations)
		d.line(x0, ys(clampf(e.Theta, -lim, lim)), x1, ys(clampf(e.Theta, -lim, lim)), "band")
		d.line(xm, ys(clampf(e.CILo, -lim, lim)), xm, ys(clampf(e.CIHi, -lim, lim)), "ci")
		for _, v := range []float64{e.CILo, e.CIHi} {
			d.line(xm-4, ys(clampf(v, -lim, lim)), xm+4, ys(clampf(v, -lim, lim)), "ci")
		}
		d.circle(xm, ys(clampf(e.Theta, -lim, lim)), 4, "bandpt", tip)
	}
	return d.finish()
}

// ---------------------------------------------------------------- bars per stratum (hours)

func barsSVG(strata []analysis.Stratum, nm analysis.Names, l loc, label string) template.HTML {
	maxAbs := 0.0
	any := false
	for _, s := range strata {
		if s.Est.Stations > 0 {
			any = true
			maxAbs = math.Max(maxAbs, math.Max(math.Abs(s.Est.Theta), math.Max(math.Abs(s.Est.CILo), math.Abs(s.Est.CIHi))))
		}
	}
	if !any {
		return l.noData(l.m.noStratum)
	}
	lim := niceLim(maxAbs)
	const w, h, ml, mr, mt, mb = 720.0, 230.0, 48.0, 12.0, 10.0, 34.0
	ys := lin(-lim, lim, h-mb, mt)
	d := newSVG(w, h, label)
	for _, v := range []float64{-lim, -lim / 2, 0, lim / 2, lim} {
		cls := "grid"
		if v == 0 {
			cls = "zero"
		}
		d.line(ml, ys(v), w-mr, ys(v), cls)
		d.text(ml-5, ys(v)+3.5, "end", "tick", l.tick(v))
	}
	d.vtext(12, (mt+h-mb)/2, axisTitle(nm, l, h-mb-mt))
	dirHints(d, nm, l, ml+4, mt, h-mb)
	n := len(strata)
	slot := (w - mr - ml) / float64(n)
	bw := math.Min(slot*0.7, 28)
	stride := 1
	if n > 12 {
		stride = 2
	}
	for i, s := range strata {
		xc := ml + slot*(float64(i)+0.5)
		if i%stride == 0 {
			d.text(xc, h-mb+13, "middle", "tick", l.label(s.Label))
		}
		if s.Est.Stations == 0 {
			continue
		}
		e := s.Est
		cls := diffClass(nm, e.Theta)
		op := "0.85"
		if e.Verdict == analysis.VerdictTooFew {
			op = "0.35"
		}
		y0, y1 := ys(0), ys(clampf(e.Theta, -lim, lim))
		tip := fmt.Sprintf(l.m.sectorTip, l.label(s.Label), l.diffCI(nm, e), e.Stations, e.Pairs, l.verdict(nm, e.Verdict))
		d.rect(xc-bw/2, math.Min(y0, y1), bw, math.Max(math.Abs(y1-y0), 1), cls, tip, "fill-opacity", op, "rx", "1")
		d.line(xc, ys(clampf(e.CILo, -lim, lim)), xc, ys(clampf(e.CIHi, -lim, lim)), "ci")
		for _, v := range []float64{e.CILo, e.CIHi} {
			d.line(xc-3, ys(clampf(v, -lim, lim)), xc+3, ys(clampf(v, -lim, lim)), "ci")
		}
	}
	return d.finish()
}

// ---------------------------------------------------------------- count bars

func countBarsSVG(keys []int, counts map[int]int, xlabel, label string, l loc) template.HTML {
	total, mx := 0, 0
	for _, k := range keys {
		total += counts[k]
		if counts[k] > mx {
			mx = counts[k]
		}
	}
	if total == 0 {
		return l.noData(l.m.nothingCounted)
	}
	top := niceCount(mx)
	const w, h, ml, mr, mt, mb = 520.0, 170.0, 44.0, 10.0, 8.0, 32.0
	ys := lin(0, float64(top), h-mb, mt)
	d := newSVG(w, h, label)
	for _, v := range []float64{0, float64(top) / 2, float64(top)} {
		cls := "grid"
		if v == 0 {
			cls = "zero"
		}
		d.line(ml, ys(v), w-mr, ys(v), cls)
		d.text(ml-5, ys(v)+3.5, "end", "tick", l.tick(v))
	}
	slot := (w - mr - ml) / float64(len(keys))
	bw := math.Min(slot*0.75, 22)
	for i, k := range keys {
		xc := ml + slot*(float64(i)+0.5)
		c := counts[k]
		if c > 0 {
			d.rect(xc-bw/2, ys(float64(c)), bw, ys(0)-ys(float64(c)), "bar", fmt.Sprintf("%d: %d", k, c), "rx", "1")
		}
		if i%2 == 0 || len(keys) <= 12 {
			d.text(xc, h-mb+13, "middle", "tick", strconv.Itoa(k))
		}
	}
	d.text((ml+w-mr)/2, h-4, "middle", "tick", xlabel)
	return d.finish()
}

func niceCount(m int) int {
	if m <= 0 {
		return 1
	}
	p := 1
	for p*10 <= m {
		p *= 10
	}
	for _, f := range []int{1, 2, 5, 10} {
		if f*p >= m {
			return f * p
		}
	}
	return 10 * p
}

// ---------------------------------------------------------------- time series

func seriesSVG(blocks []analysis.BlockPoint, nm analysis.Names, l loc, label string) template.HTML {
	var bs []analysis.BlockPoint
	for _, b := range blocks {
		if !b.Mid.IsZero() {
			bs = append(bs, b)
		}
	}
	if len(bs) == 0 {
		return l.noData(l.m.noBlocks)
	}
	sort.SliceStable(bs, func(i, j int) bool { return bs[i].Mid.Before(bs[j].Mid) })
	var gaps []float64
	for i := 1; i < len(bs); i++ {
		if g := bs[i].Mid.Sub(bs[i-1].Mid).Seconds(); g > 0 {
			gaps = append(gaps, g)
		}
	}
	bw := 300.0
	if len(gaps) > 0 {
		sort.Float64s(gaps)
		bw = gaps[len(gaps)/2]
	}
	t0 := bs[0].Mid.Add(-time.Duration(bw/2) * time.Second)
	t1 := bs[len(bs)-1].Mid.Add(time.Duration(bw/2) * time.Second)
	const w, ml, mr = 720.0, 48.0, 24.0
	const p1t, p1b, p2t, p2b, h = 10.0, 150.0, 190.0, 290.0, 322.0
	xs := lin(0, t1.Sub(t0).Seconds(), ml, w-mr)
	X := func(t time.Time) float64 { return xs(t.Sub(t0).Seconds()) }
	snrLo, snrHi := math.Inf(1), math.Inf(-1)
	dMax := 0.0
	for _, b := range bs {
		if b.Reports > 0 && finite(b.MeanSNR) {
			snrLo, snrHi = math.Min(snrLo, b.MeanSNR), math.Max(snrHi, b.MeanSNR)
		}
		if b.HasDelta && finite(b.MeanDelta) {
			dMax = math.Max(dMax, math.Abs(b.MeanDelta))
		}
	}
	if snrLo > snrHi {
		snrLo, snrHi = -20, 0
	}
	snrLo, snrHi = math.Floor(snrLo-1), math.Ceil(snrHi+1)
	lim := niceLim(dMax)
	y1 := lin(snrLo, snrHi, p1b, p1t)
	y2 := lin(-lim, lim, p2b, p2t)
	d := newSVG(w, h, label)
	// sun shading in both panels; each block owns the span between the midpoints
	// to its neighbours, so short or overlapping blocks never shade twice.
	for i, b := range bs {
		cls := ""
		switch {
		case b.SunElev <= -12:
			cls = "sun-night"
		case b.SunElev < 6:
			cls = "sun-tw"
		}
		if cls == "" {
			continue
		}
		x0, x1 := X(t0), X(t1)
		if i > 0 {
			x0 = (X(bs[i-1].Mid) + X(b.Mid)) / 2
		}
		if i < len(bs)-1 {
			x1 = (X(b.Mid) + X(bs[i+1].Mid)) / 2
		}
		if x1 <= x0 {
			continue
		}
		tip := fmt.Sprintf(l.m.sunTip, b.Index, l.num(b.SunElev, 0))
		d.rect(x0, p1t, x1-x0, p1b-p1t, cls, tip)
		d.rect(x0, p2t, x1-x0, p2b-p2t, cls, tip)
	}
	for _, v := range []float64{snrLo, (snrLo + snrHi) / 2, snrHi} {
		d.line(ml, y1(v), w-mr, y1(v), "grid")
		d.text(ml-5, y1(v)+3.5, "end", "tick", l.tick(v))
	}
	for _, v := range []float64{-lim, 0, lim} {
		cls := "grid"
		if v == 0 {
			cls = "zero"
		}
		d.line(ml, y2(v), w-mr, y2(v), cls)
		d.text(ml-5, y2(v)+3.5, "end", "tick", l.tick(v))
	}
	d.vtext(12, (p1t+p1b)/2, l.m.meanSNRAxis)
	d.vtext(12, (p2t+p2b)/2, axisTitle(nm, l, p2b-p2t))
	dirHints(d, nm, l, ml+4, p2t, p2b)
	span := t1.Sub(t0)
	layout := "15:04"
	if span > 24*time.Hour {
		layout = l.m.seriesDay
	}
	for i := 0; i <= 5; i++ {
		t := t0.Add(span * time.Duration(i) / 5)
		d.line(X(t), p2b, X(t), p2b+4, "zero")
		d.text(X(t), p2b+16, "middle", "tick", t.UTC().Format(layout))
	}
	d.text((ml+w-mr)/2, h-3, "middle", "tick", l.m.timeAxis)
	for _, b := range bs {
		if b.Reports > 0 && finite(b.MeanSNR) {
			side := nm.A
			if b.Side == analysis.SideB {
				side = nm.B
			}
			tip := fmt.Sprintf(l.m.blockTip, b.Index, side, l.num(b.MeanSNR, 1), b.Reports, b.Stations)
			x, y := X(b.Mid), y1(b.MeanSNR)
			if b.Side == analysis.SideB {
				d.rect(x-3.5, y-3.5, 7, 7, "pb ring", tip)
			} else {
				d.circle(x, y, 4, "pa ring", tip)
			}
		}
		if b.HasDelta && finite(b.MeanDelta) {
			d.circle(X(b.Mid), y2(clampf(b.MeanDelta, -lim, lim)), 3.5, diffClass(nm, b.MeanDelta)+" ring",
				fmt.Sprintf(l.m.blockDeltaTip, b.Index, l.diff(nm, b.MeanDelta)))
		}
	}
	return d.finish()
}

// ---------------------------------------------------------------- antenna names

// charW is the approximate width of one character of chart text (10 px font).
const charW = 5.6

// chartMax is the most characters of a name in chart text; longer names end in an
// ellipsis. Captions and tooltips keep the full names.
const chartMax = 22

// chartName shortens a long name for chart text.
func chartName(s string) string {
	r := []rune(s)
	if len(r) <= chartMax {
		return s
	}
	return strings.TrimSpace(string(r[:chartMax-1])) + "…"
}

// axisTitle is the y axis title of a difference chart, "<B> − <A> (dB)", or the
// short "difference (dB)" where that does not fit the axis length avail (px); the
// coloured direction hints then say which way is which.
func axisTitle(nm analysis.Names, l loc, avail float64) string {
	t := nm.B + " − " + nm.A + " (dB)"
	if float64(len([]rune(t)))*charW > avail-8 {
		return l.m.diffAxis
	}
	return t
}

// diffClass colours by the stronger side: "pos" (B colour), "neg" (A colour) or
// the neutral "dn" for no difference.
func diffClass(nm analysis.Names, v float64) string {
	switch {
	case nm.Stronger(v) == "":
		return "dn"
	case v > 0:
		return "pos"
	}
	return "neg"
}

// dirHints writes "▲ <B> better" below the top and "▼ <A> better" above the
// bottom of a difference plot area, at x, in the antenna colours. Call it before
// the data, so that the data are drawn over the hints.
func dirHints(d *svgDoc, nm analysis.Names, l loc, x, top, bottom float64) {
	d.text(x, top+11, "start", "tick hint-b", fmt.Sprintf(l.m.hintUp, chartName(nm.B)))
	d.text(x, bottom-5, "start", "tick hint-a", fmt.Sprintf(l.m.hintDown, chartName(nm.A)))
}

// diffCI is "<stronger> stronger by 3.0 dB (95 % CI 2.0 to 4.0 dB)". The interval
// is turned to the direction of the stronger side; with no difference it is B
// minus A and says so ("-1.0 to +0.9 dB, positive = <B> stronger").
func (l loc) diffCI(nm analysis.Names, e analysis.Estimate) string {
	return l.diff(nm, e.Theta) + " (" + l.m.ciWord + " " + l.ci(nm, e.Theta, e.CILo, e.CIHi) + ")"
}
