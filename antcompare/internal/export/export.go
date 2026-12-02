package export

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/decodes"
	"antcompare/internal/session"
)

// Options for Build.
type Options struct {
	Call string // own callsign as sent to PSKReporter (call A)
	// CallB is the second callsign of a two-call test ("" = one call). With call
	// events in the session, the sender call of a TX spot alone gives the antenna
	// (call A = antenna A, call B = antenna B). RX spots carry the configured call
	// (WSJT-X reports to PSKReporter under it): Timeline.RXCall.
	CallB string
	Loc   string // own 6-character locator
	Mode  string // mode label for the page, e.g. "FT8"
	// RXDecodes are the own WSJT-X decodes of the run (75auto recording). When not
	// nil, RX comes from them alone and the PSK Reporter RX spots are not used for
	// RX; nil = RX from PSK Reporter.
	RXDecodes []decodes.Decode
	// RXNote says why the decodes are not used ("" = no note), for the summary and
	// the data-quality notes.
	RXNote string
}

// RXSource is RXFromDecodes or RXFromPSK.
func (o Options) RXSource() string {
	if o.RXDecodes != nil {
		return RXFromDecodes
	}
	return RXFromPSK
}

// Stats counts what happened to the fetched spots.
type Stats struct {
	Fetched int
	Kept    map[string]map[string]int // dir -> antenna -> spots
	Dropped map[string]map[string]int // dir -> reason -> spots
	Skipped int                       // not this call, not this band, not PSKReporter

	RXSource    string // RXFromDecodes or RXFromPSK
	RXNote      string // why the decodes are not used ("" = no note)
	PSKRXUnused int    // PSK Reporter RX spots not used: RX comes from the decodes
	Decodes     int    // decodes of other stations in the run window
	OwnDecodes  int    // decodes with an own call as sender (not counted)
}

// Build labels every spot of the run and returns the HB9HIT file plus counts.
func Build(tl Timeline, spots []HorstSpot, o Options) (HBFile, Stats) {
	return buildLabelled(tl, spots, o, nil)
}

// labelled is one spot that got an antenna label.
type labelled struct {
	Spot  HorstSpot
	Dir   string
	Other string // the other station
	Label string
	Port  string
	Slot  time.Time // FT8 slot start the spot was assigned to
	Call  string    // own call of the spot (upper case)
	// Decode: the spot is an own decode, its slot is exact and it has no report
	// time stamp.
	Decode bool
}

// callAtSlot is the call that was active at the middle of the slot.
func callAtSlot(tl Timeline, slot time.Time) string {
	c, _ := tl.CallAt(slot.Add(500 * time.Millisecond))
	return c
}

// buildLabelled is the labelling loop shared by Build and BuildRun. accept (may be
// nil) is called for every labelled spot; if it returns false the spot is counted as
// dropped (DropNoSlot) instead of kept.
func buildLabelled(tl Timeline, spots []HorstSpot, o Options, accept func(labelled) bool) (HBFile, Stats) {
	call := strings.ToUpper(o.Call)
	callB := strings.ToUpper(o.CallB)
	rowB := call
	if callB != "" {
		rowB = callB
	}
	own := func(c string) bool { return strings.EqualFold(c, call) || (callB != "" && strings.EqualFold(c, callB)) }
	twoCalls := callB != "" && tl.HasCalls()
	// When antcompare set the call (any test with call events, one call or two),
	// WSJT-X still reports what it hears under its configured call.
	rxCall := call
	if tl.HasCalls() {
		rxCall = tl.RXCall(call)
	}
	ownRX := func(c string) bool { return own(c) || strings.EqualFold(c, rxCall) }
	st := Stats{Fetched: len(spots), Kept: map[string]map[string]int{}, Dropped: map[string]map[string]int{},
		RXSource: o.RXSource(), RXNote: o.RXNote}
	fromDecodes := o.RXDecodes != nil
	f := HBFile{
		App: "hb9hit-ft8-compare", Version: 1, AppVersion: "1.68",
		Exported: time.Now().UTC().Format(time.RFC3339),
		Form: HBForm{
			Rows:   []HBRow{{C: call, L: o.Loc, A: tl.A.Label}, {C: rowB, L: o.Loc, A: tl.B.Label}},
			Window: fmt.Sprint(int(math.Ceil(tl.End.Sub(tl.Start).Minutes()))),
			Band:   tl.Band, Dir: "both",
		},
		Spots: []HBSpot{},
	}
	for _, s := range spots {
		if s.SourceType != "mqtt" || (tl.Band != "" && s.Band != tl.Band) {
			st.Skipped++
			continue
		}
		var dir, other, used string
		switch {
		case own(s.Sender):
			dir, other, used = DirTX, s.Receiver, strings.ToUpper(s.Sender)
		case ownRX(s.Receiver):
			dir, other, used = DirRX, s.Sender, strings.ToUpper(s.Receiver)
		default:
			st.Skipped++
			continue
		}
		if dir == DirRX && fromDecodes {
			st.PSKRXUnused++
			continue
		}
		var label, port, reason string
		var slot time.Time
		if twoCalls && dir == DirTX {
			label, port, slot, reason = tl.labelByCall(used, s.T)
		} else {
			label, port, slot, reason = tl.labelSpotSlot(dir, s.T)
			if label != "" && twoCalls && tl.Control == "calls" {
				// RX in a control run: the antenna stays on A; the call decides the side.
				switch tl.callSide(callAtSlot(tl, slot)) {
				case "A":
					label = tl.A.Label
				case "B":
					label = tl.B.Label
				default:
					label, reason = "", DropCallNotActive
				}
			}
		}
		if label == "" {
			bump(st.Dropped, dir, reason)
			continue
		}
		if accept != nil && !accept(labelled{Spot: s, Dir: dir, Other: other, Label: label, Port: port, Slot: slot, Call: used}) {
			bump(st.Dropped, dir, DropNoSlot)
			continue
		}
		bump(st.Kept, dir, label)
		f.Spots = append(f.Spots, NewHBSpot(label, dir, used, o.Loc, other, s.Locator,
			s.T, s.SNR, tl.FreqAt(time.Unix(s.T, 0)), s.Band, o.Mode))
	}
	if fromDecodes {
		labelDecodes(tl, o.RXDecodes, spots, rxCall, own, twoCalls, o, accept, &st, &f)
	}
	return f, st
}

func bump(m map[string]map[string]int, a, b string) {
	if m[a] == nil {
		m[a] = map[string]int{}
	}
	m[a][b]++
}

// Delta is the comparison of B against A over counterparts heard by both.
type Delta struct {
	Common       int
	Mean, Median float64
	Better       int // counterparts where B is better than A
	Worse        int
}

// Compare averages the SNR per counterpart and antenna, then takes B minus A for
// every counterpart present on both antennas ("whole window" in HB9HIT terms).
func Compare(spots []HBSpot, dir, a, b string, keep func(HBSpot) bool) Delta {
	type acc struct{ sum, n float64 }
	per := map[string]map[string]*acc{}
	for _, s := range spots {
		if s.Dir != dir || (keep != nil && !keep(s)) {
			continue
		}
		if per[s.Sender] == nil {
			per[s.Sender] = map[string]*acc{}
		}
		x := per[s.Sender][s.Antenna]
		if x == nil {
			x = &acc{}
			per[s.Sender][s.Antenna] = x
		}
		x.sum += float64(s.SNR)
		x.n++
	}
	var ds []float64
	var d Delta
	for _, m := range per {
		xa, xb := m[a], m[b]
		if xa == nil || xb == nil {
			continue
		}
		v := xb.sum/xb.n - xa.sum/xa.n
		ds = append(ds, v)
		switch {
		case v > 0.5:
			d.Better++
		case v < -0.5:
			d.Worse++
		}
	}
	d.Common = len(ds)
	if d.Common == 0 {
		return d
	}
	sort.Float64s(ds)
	sum := 0.0
	for _, v := range ds {
		sum += v
	}
	d.Mean = sum / float64(len(ds))
	if n := len(ds); n%2 == 1 {
		d.Median = ds[n/2]
	} else {
		d.Median = (ds[n/2-1] + ds[n/2]) / 2
	}
	return d
}

// WriteSummary prints counts and the comparison of the two antennas overall, by
// distance and by direction sector. Every line names the antenna that is stronger.
func WriteSummary(w io.Writer, tl Timeline, f HBFile, st Stats) {
	a, b := tl.A.Label, tl.B.Label
	nm := summaryNames(tl)
	fmt.Fprintf(w, "Antenna A: %s, antenna B: %s\n", antennaText(tl.A), antennaText(tl.B))
	if tl.CallA != "" && tl.CallB != "" {
		if tl.Control == "calls" {
			fmt.Fprintf(w, "Control run: both calls on %s. Side A is call %s, side B is call %s; the lines below name the calls.\n",
				nm.A, tl.CallA, tl.CallB)
			nm = analysis.CallNames(tl.CallA, tl.CallB)
		} else {
			fmt.Fprintf(w, "Calls: %s on %s, %s on %s\n", tl.CallA, nm.A, tl.CallB, nm.B)
		}
	}
	fmt.Fprintf(w, "Run %s .. %s UTC (%s), band %s\n", tl.Start.UTC().Format("2006-01-02 15:04"),
		tl.End.UTC().Format("15:04"), tl.End.Sub(tl.Start).Round(time.Minute), tl.Band)
	fmt.Fprintf(w, "Spots fetched %d, other/skipped %d\n", st.Fetched, st.Skipped)
	writeRXSource(w, st)
	for _, dir := range []string{DirTX, DirRX} {
		name := map[string]string{DirTX: "TX (who hears me)", DirRX: "RX (who I hear)"}[dir]
		unit := "spots"
		if dir == DirRX && st.RXSource == RXFromDecodes {
			unit = "decodes"
		}
		fmt.Fprintf(w, "\n%s: %s %d %s, %s %d %s", name, nm.A, st.Kept[dir][a], unit, nm.B, st.Kept[dir][b], unit)
		if len(st.Dropped[dir]) > 0 {
			var parts []string
			for r, n := range st.Dropped[dir] {
				parts = append(parts, fmt.Sprintf("%s %d", r, n))
			}
			sort.Strings(parts)
			fmt.Fprintf(w, "; dropped: %s", strings.Join(parts, ", "))
		}
		fmt.Fprintln(w)
		all := Compare(f.Spots, dir, a, b, nil)
		if all.Common == 0 {
			fmt.Fprintln(w, "  no counterpart heard on both antennas")
			continue
		}
		fmt.Fprintf(w, "  %d stations heard on both antennas: %s on average (%s); %s stronger at %d stations, %s at %d (by more than 0.5 dB)\n",
			all.Common, nm.Diff(all.Mean), medianText(nm, all.Mean, all.Median), nm.B, all.Better, nm.A, all.Worse)
		fmt.Fprintf(w, "  In the rows below: %s minus %s in dB, positive = %s stronger, negative = %s stronger.\n", nm.B, nm.A, nm.B, nm.A)
		fmt.Fprintln(w, "  by distance:")
		for _, band := range []struct {
			name   string
			lo, hi int
		}{{"<500 km", 0, 500}, {"500-1500 km", 500, 1500}, {"1500-3000 km", 1500, 3000}, {">3000 km", 3000, 1 << 30}} {
			d := Compare(f.Spots, dir, a, b, func(s HBSpot) bool { return s.Dist != nil && *s.Dist >= band.lo && *s.Dist < band.hi })
			writeRow(w, nm, band.name, d)
		}
		fmt.Fprintln(w, "  by direction:")
		for i, name := range []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"} {
			c := float64(i * 45)
			d := Compare(f.Spots, dir, a, b, func(s HBSpot) bool {
				if s.Azimuth == nil {
					return false
				}
				diff := math.Mod(float64(*s.Azimuth)-c+540, 360) - 180
				return diff >= -22.5 && diff < 22.5
			})
			writeRow(w, nm, name, d)
		}
	}
}

// writeRXSource says where RX comes from and what happened to the other source.
func writeRXSource(w io.Writer, st Stats) {
	n := 0
	for _, k := range st.Kept[DirRX] {
		n += k
	}
	if line := analysis.RXSourceText(st.RXSource, n); line != "" {
		fmt.Fprintln(w, line)
	}
	if st.RXSource == RXFromDecodes {
		fmt.Fprintf(w, "  decodes of other stations in the run window %d (own calls %d, not counted); PSK Reporter RX spots not used for RX %d\n",
			st.Decodes, st.OwnDecodes, st.PSKRXUnused)
	}
	if st.RXNote != "" {
		fmt.Fprintf(w, "  75auto decodes not used: %s\n", st.RXNote)
	}
}

// summaryNames are the antenna names for display (analysis.NamesOf).
func summaryNames(tl Timeline) analysis.Names {
	return analysis.NamesOf(analysis.Antenna{Port: tl.A.Port, Label: tl.A.Label}, analysis.Antenna{Port: tl.B.Port, Label: tl.B.Label})
}

// antennaText is "label (port)", or the one of the two that is set.
func antennaText(a session.Antenna) string {
	switch {
	case a.Label != "" && a.Port != "":
		return a.Label + " (" + a.Port + ")"
	case a.Label != "":
		return a.Label
	case a.Port != "":
		return a.Port
	}
	return "unknown"
}

// medianText gives the median in the direction of the mean: "median 3.0 dB" when
// it favours the same antenna, else "median: <other> stronger by 0.5 dB".
func medianText(nm analysis.Names, mean, median float64) string {
	sm, sd := nm.Stronger(mean), nm.Stronger(median)
	switch {
	case sd == "":
		return "median 0.0 dB"
	case sm == "" || sm != sd:
		return "median: " + nm.Diff(median)
	}
	return fmt.Sprintf("median %.1f dB", math.Abs(median))
}

func writeRow(w io.Writer, nm analysis.Names, name string, d Delta) {
	if d.Common == 0 {
		fmt.Fprintf(w, "    %-13s -\n", name)
		return
	}
	who := "no difference"
	if s := nm.Stronger(d.Mean); s != "" {
		who = s + " stronger"
	}
	fmt.Fprintf(w, "    %-13s %3d stations  %5s dB (median %5s)  %s\n", name, d.Common, analysis.Signed1(d.Mean), analysis.Signed1(d.Median), who)
}
