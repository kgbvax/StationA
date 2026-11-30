package export

import (
	"sort"
	"time"

	"antcompare/internal/session"
)

// SlotSeconds is the FT8 period.
const SlotSeconds = 15

// Timeline answers "which port was on the air" and "was I transmitting" for any
// moment of a recorded session.
type Timeline struct {
	Start, End time.Time
	Band       string
	A, B       session.Antenna
	ports      []change // ant-switch selected, time ordered
	txs        []interval
	freqs      []freqAt
}

type change struct {
	t    time.Time
	port string
}

type interval struct{ from, to time.Time }

type freqAt struct {
	t  time.Time
	hz int64
}

// NewTimeline builds a timeline from session events. A TX interval still open at
// the end is closed at the last event.
func NewTimeline(evs []session.Event) Timeline {
	var tl Timeline
	var txOpen *time.Time
	for _, e := range evs {
		if tl.Start.IsZero() || e.T.Before(tl.Start) {
			tl.Start = e.T
		}
		if e.T.After(tl.End) {
			tl.End = e.T
		}
		switch e.Kind {
		case session.KindStart:
			tl.Band = e.Band
			if e.A != nil {
				tl.A = *e.A
			}
			if e.B != nil {
				tl.B = *e.B
			}
		case session.KindPort:
			tl.ports = append(tl.ports, change{e.T, e.Port})
		case session.KindFreq:
			tl.freqs = append(tl.freqs, freqAt{e.T, e.FreqHz})
		case session.KindTX:
			if e.TX == "tx" && txOpen == nil {
				t := e.T
				txOpen = &t
			} else if e.TX != "tx" && txOpen != nil {
				tl.txs = append(tl.txs, interval{*txOpen, e.T})
				txOpen = nil
			}
		}
	}
	if txOpen != nil {
		tl.txs = append(tl.txs, interval{*txOpen, tl.End})
	}
	sort.SliceStable(tl.ports, func(i, j int) bool { return tl.ports[i].t.Before(tl.ports[j].t) })
	return tl
}

// PortAt is the selected port at t ("" if unknown).
func (tl Timeline) PortAt(t time.Time) string {
	p := ""
	for _, c := range tl.ports {
		if c.t.After(t) {
			break
		}
		p = c.port
	}
	return p
}

// StablePort is the port if it did not change in [from, to], else "".
func (tl Timeline) StablePort(from, to time.Time) string {
	p := tl.PortAt(from)
	for _, c := range tl.ports {
		if c.t.After(from) && !c.t.After(to) && c.port != p {
			return ""
		}
	}
	return p
}

// TXIn reports whether any TX interval overlaps [from, to).
func (tl Timeline) TXIn(from, to time.Time) bool {
	for _, iv := range tl.txs {
		if iv.from.Before(to) && iv.to.After(from) {
			return true
		}
	}
	return false
}

// FreqAt is the last known VFO frequency at or before t (0 if none).
func (tl Timeline) FreqAt(t time.Time) int64 {
	var hz int64
	for _, f := range tl.freqs {
		if f.t.After(t) {
			break
		}
		hz = f.hz
	}
	if hz == 0 && len(tl.freqs) > 0 {
		hz = tl.freqs[0].hz
	}
	return hz
}

// Label maps a port to its antenna label ("" if the port is neither A nor B).
func (tl Timeline) Label(port string) string {
	switch port {
	case "":
		return ""
	case tl.A.Port:
		return tl.A.Label
	case tl.B.Port:
		return tl.B.Label
	}
	return ""
}

// Candidate FT8 slots for a PSKReporter time stamp. Reporters stamp a spot with the
// slot start (most), or with the decode time: up to a few seconds after the slot end,
// or late in the slot (early decoders). A report may also be about 2 s early (clock
// offset). So the slot is any S with S-2 <= t <= S+15+5.
const (
	earlySlack = 2
	lateSlack  = 5
)

func candidateSlots(t int64) []int64 {
	var out []int64
	first := floorSlot(t - SlotSeconds - lateSlack)
	for s := first; s <= t+earlySlack; s += SlotSeconds {
		if s-earlySlack <= t && t <= s+SlotSeconds+lateSlack {
			out = append(out, s)
		}
	}
	return out
}

func floorSlot(t int64) int64 {
	r := t % SlotSeconds
	if r < 0 {
		r += SlotSeconds
	}
	return t - r
}
