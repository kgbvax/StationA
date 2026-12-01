package report

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"strconv"
	"strings"
)

// svgDoc is a tiny SVG writer. Every attribute value and every text node passes
// through html.EscapeString, so callers cannot inject markup. The finished
// document is returned as template.HTML only after that escaping.
type svgDoc struct {
	b strings.Builder
}

// newSVG opens an <svg> element with a viewBox and an accessible label.
func newSVG(w, h float64, label string) *svgDoc {
	d := &svgDoc{}
	fmt.Fprintf(&d.b, `<svg class="chart" viewBox="0 0 %s %s" width="%s" height="%s" role="img" aria-label="%s">`,
		num(w), num(h), num(w), num(h), html.EscapeString(label))
	return d
}

// finish closes the root element and returns the markup.
func (d *svgDoc) finish() template.HTML {
	d.b.WriteString("</svg>")
	return template.HTML(d.b.String()) // #nosec: all content was escaped on the way in
}

func (d *svgDoc) attrs(kv []string) {
	for i := 0; i+1 < len(kv); i += 2 {
		d.b.WriteByte(' ')
		d.b.WriteString(html.EscapeString(kv[i]))
		d.b.WriteString(`="`)
		d.b.WriteString(html.EscapeString(kv[i+1]))
		d.b.WriteByte('"')
	}
}

// open writes a start tag without closing it as empty.
func (d *svgDoc) open(tag string, kv ...string) {
	d.b.WriteByte('<')
	d.b.WriteString(tag)
	d.attrs(kv)
	d.b.WriteByte('>')
}

func (d *svgDoc) close(tag string) {
	d.b.WriteString("</" + tag + ">")
}

// el writes a complete element; a non-empty title becomes the tooltip child.
func (d *svgDoc) el(tag, title string, kv ...string) {
	d.b.WriteByte('<')
	d.b.WriteString(tag)
	d.attrs(kv)
	if title == "" {
		d.b.WriteString("/>")
		return
	}
	d.b.WriteString("><title>")
	d.b.WriteString(html.EscapeString(title))
	d.b.WriteString("</title></")
	d.b.WriteString(tag)
	d.b.WriteByte('>')
}

// text writes a <text> node. anchor is start, middle or end.
func (d *svgDoc) text(x, y float64, anchor, class, s string) {
	d.b.WriteString(`<text x="` + num(x) + `" y="` + num(y) + `"`)
	if anchor != "" && anchor != "start" {
		d.b.WriteString(` text-anchor="` + html.EscapeString(anchor) + `"`)
	}
	if class != "" {
		d.b.WriteString(` class="` + html.EscapeString(class) + `"`)
	}
	d.b.WriteByte('>')
	d.b.WriteString(html.EscapeString(s))
	d.b.WriteString("</text>")
}

// vtext writes text rotated by -90 degrees around its anchor (axis titles).
func (d *svgDoc) vtext(x, y float64, s string) {
	d.b.WriteString(`<text transform="rotate(-90 ` + num(x) + ` ` + num(y) + `)" x="` + num(x) + `" y="` + num(y) + `" text-anchor="middle">`)
	d.b.WriteString(html.EscapeString(s))
	d.b.WriteString("</text>")
}

func (d *svgDoc) line(x1, y1, x2, y2 float64, class string) {
	d.el("line", "", "x1", num(x1), "y1", num(y1), "x2", num(x2), "y2", num(y2), "class", class)
}

func (d *svgDoc) rect(x, y, w, h float64, class, title string, extra ...string) {
	kv := append([]string{"x", num(x), "y", num(y), "width", num(w), "height", num(h), "class", class}, extra...)
	d.el("rect", title, kv...)
}

func (d *svgDoc) circle(cx, cy, r float64, class, title string, extra ...string) {
	kv := append([]string{"cx", num(cx), "cy", num(cy), "r", num(r), "class", class}, extra...)
	d.el("circle", title, kv...)
}

func (d *svgDoc) path(path, class, title string, extra ...string) {
	kv := append([]string{"d", path, "class", class}, extra...)
	d.el("path", title, kv...)
}

// num formats a coordinate: at most three decimals, never NaN or infinity.
func num(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	v = math.Round(v*1000) / 1000
	if v == 0 {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// fnum formats a value with d decimals for display; a dash for missing values.
func fnum(v float64, d int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "–"
	}
	s := strconv.FormatFloat(v, 'f', d, 64)
	if strings.Trim(s, "-0.") == "" {
		s = strings.TrimPrefix(s, "-")
	}
	return s
}

// fsigned is fnum with an explicit plus sign.
func fsigned(v float64, d int) string {
	s := fnum(v, d)
	if s == "–" || strings.HasPrefix(s, "-") {
		return s
	}
	if strings.Trim(s, "0.") == "" {
		return s
	}
	return "+" + s
}

// fp formats a p-value.
func fp(p float64) string {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return "–"
	}
	if p < 0.001 {
		return "<0.001"
	}
	return strconv.FormatFloat(p, 'f', 3, 64)
}

func clampf(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	return math.Max(lo, math.Min(hi, v))
}

// lin returns a linear map from the domain [d0,d1] to the range [r0,r1].
func lin(d0, d1, r0, r1 float64) func(float64) float64 {
	if d1 == d0 {
		return func(float64) float64 { return (r0 + r1) / 2 }
	}
	return func(v float64) float64 { return r0 + (v-d0)/(d1-d0)*(r1-r0) }
}

// niceLim picks a symmetric dB axis limit for a largest absolute value m.
func niceLim(m float64) float64 {
	if math.IsNaN(m) || math.IsInf(m, 0) {
		return 10
	}
	for _, c := range []float64{2, 4, 6, 10, 15, 20, 30, 40} {
		if m <= c {
			return c
		}
	}
	return 40
}

func tickLabel(v float64) string {
	return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
}

func noData(what string) template.HTML {
	return template.HTML(`<p class="nodata">` + html.EscapeString("no data: "+what) + `</p>`)
}
