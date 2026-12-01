package export

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"
)

// Options for Build.
type Options struct {
	Call string // own callsign as sent to PSKReporter (call A)
	// CallB is the second callsign of a two-call test ("" = one call). With call
	// events in the session, a TX spot counts only when its sender is the call that
	// was active in its slot and the antenna of that call agrees with the port.
	CallB string
	Loc   string // own 6-character locator
	Mode  string // mode label for the page, e.g. "FT8"
}

// Stats counts what happened to the fetched spots.
type Stats struct {
	Fetched int
	Kept    map[string]map[string]int // dir -> antenna -> spots
	Dropped map[string]map[string]int // dir -> reason -> spots
	Skipped int                       // not this call, not this band, not PSKReporter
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
}

// callAtSlot is the call that was active at the middle of the slot.
func callAtSlot(tl Timeline, slot time.Time) string {
	c, _ := tl.CallAt(slot.Add(500 * time.Millisecond))
	return c
}

// checkCall is the callsign-first check of a spot in a two-call test. A TX spot
// must carry the call that was active in its slot, and the antenna requested for
// that call must be the port on the air. An RX spot (the receiver call stays the
// configured call) needs no call check.
func (tl Timeline) checkCall(dir, used, port string, slot time.Time) string {
	if dir != DirTX {
		return ""
	}
	active, reqPort := tl.CallAt(slot.Add(500 * time.Millisecond))
	if !strings.EqualFold(active, used) {
		return DropCallNotActive
	}
	if reqPort != "" && reqPort != port && tl.Control != "calls" {
		return DropCallPort
	}
	return ""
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
	st := Stats{Fetched: len(spots), Kept: map[string]map[string]int{}, Dropped: map[string]map[string]int{}}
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
		case own(s.Receiver):
			dir, other, used = DirRX, s.Sender, strings.ToUpper(s.Receiver)
		default:
			st.Skipped++
			continue
		}
		label, port, slot, reason := tl.labelSpotSlot(dir, s.T)
		if label == "" {
			bump(st.Dropped, dir, reason)
			continue
		}
		if tl.HasCalls() {
			if reason := tl.checkCall(dir, used, port, slot); reason != "" {
				bump(st.Dropped, dir, reason)
				continue
			}
			if tl.Control == "calls" {
				// The antenna stays on A; the call decides the side.
				side := tl.callSide(callAtSlot(tl, slot))
				if side == "" {
					bump(st.Dropped, dir, DropCallNotActive)
					continue
				}
				label = tl.A.Label
				if side == "B" {
					label = tl.B.Label
				}
			}
		}
		if accept != nil && !accept(labelled{Spot: s, Dir: dir, Other: other, Label: label, Port: port, Slot: slot, Call: used}) {
			bump(st.Dropped, dir, DropNoSlot)
			continue
		}
		bump(st.Kept, dir, label)
		f.Spots = append(f.Spots, NewHBSpot(label, dir, used, o.Loc, other, s.Locator,
			s.T, s.SNR, tl.FreqAt(time.Unix(s.T, 0)), s.Band, o.Mode))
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

// WriteSummary prints counts and the B-minus-A comparison overall, by distance and
// by direction sector.
func WriteSummary(w io.Writer, tl Timeline, f HBFile, st Stats) {
	a, b := tl.A.Label, tl.B.Label
	fmt.Fprintf(w, "Run %s .. %s UTC (%s), band %s\n", tl.Start.UTC().Format("2006-01-02 15:04"),
		tl.End.UTC().Format("15:04"), tl.End.Sub(tl.Start).Round(time.Minute), tl.Band)
	fmt.Fprintf(w, "Spots fetched %d, other/skipped %d\n", st.Fetched, st.Skipped)
	for _, dir := range []string{DirTX, DirRX} {
		name := map[string]string{DirTX: "TX (who hears me)", DirRX: "RX (who I hear)"}[dir]
		fmt.Fprintf(w, "\n%s: %s %d spots, %s %d spots", name, a, st.Kept[dir][a], b, st.Kept[dir][b])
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
		fmt.Fprintf(w, "  %s minus %s, %d common stations: mean %+.1f dB, median %+.1f dB (%d better, %d worse)\n",
			b, a, all.Common, all.Mean, all.Median, all.Better, all.Worse)
		fmt.Fprintln(w, "  by distance:")
		for _, band := range []struct {
			name   string
			lo, hi int
		}{{"<500 km", 0, 500}, {"500-1500 km", 500, 1500}, {"1500-3000 km", 1500, 3000}, {">3000 km", 3000, 1 << 30}} {
			d := Compare(f.Spots, dir, a, b, func(s HBSpot) bool { return s.Dist != nil && *s.Dist >= band.lo && *s.Dist < band.hi })
			writeRow(w, band.name, d)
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
			writeRow(w, name, d)
		}
	}
}

func writeRow(w io.Writer, name string, d Delta) {
	if d.Common == 0 {
		fmt.Fprintf(w, "    %-13s -\n", name)
		return
	}
	fmt.Fprintf(w, "    %-13s %3d stations  mean %+5.1f dB  median %+5.1f dB\n", name, d.Common, d.Mean, d.Median)
}
