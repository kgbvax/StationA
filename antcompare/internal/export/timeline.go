package export

import (
	"sort"
	"strings"
	"time"

	"antcompare/internal/session"
)

// SlotSeconds is the FT8 period.
const SlotSeconds = 15

// Timeline answers "which port was on the air" and "was I transmitting" for any
// moment of a recorded session.
type Timeline struct {
	Start, End time.Time
	// Block0 is the start of block 0 in an antcompare test (zero if not recorded):
	// the slots before it are the warm-up and the wait for the block boundary.
	Block0 time.Time
	Band   string
	A, B   session.Antenna
	ports  []change // ant-switch selected, time ordered
	txs    []interval
	freqs  []freqAt

	// The two-call test: the calls named in the start event, and the calls that
	// WSJT-X reported as active (time ordered).
	CallA, CallB string
	Control      string // "calls": the antenna stays on A, only the calls alternate
	Primary      string // the configured call of WSJT-X ("" in older sessions)
	calls        []callAt
	// Counts of what happened in the run, for the data-quality notes.
	Quality Quality
}

// callAt is "the DE call became call" with the port that was requested for it.
type callAt struct {
	t          time.Time
	call, port string
}

// Quality counts the events of a two-call test that touch the data quality.
type Quality struct {
	CallChanges int            // calls that became active
	Deferred    int            // call changes that were deferred at least once
	Failed      int            // call changes that failed
	Halts       map[string]int // halts by cause
	TxLines     int
	OddTx       int // transmitted periods in an odd slot
	Notes       []string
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

// block0NotePrefix starts the orchestrator note that marks block 0.
const block0NotePrefix = "block 0 starts at "

// NewTimeline builds a timeline from session events. A TX interval still open at
// the end is closed at the last event.
func NewTimeline(evs []session.Event) Timeline {
	var tl Timeline
	tl.Quality.Halts = map[string]int{}
	var txOpen *time.Time
	var block0Note time.Time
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
			tl.CallA, tl.CallB = strings.ToUpper(e.CallA), strings.ToUpper(e.CallB)
			tl.Control, tl.Primary = e.Control, strings.ToUpper(e.Primary)
		case session.KindCall:
			if e.Call == nil {
				break
			}
			switch e.Call.State {
			case session.CallActive:
				tl.calls = append(tl.calls, callAt{e.T, strings.ToUpper(e.Call.Call), e.Call.Port})
				tl.Quality.CallChanges++
			case "deferred":
				tl.Quality.Deferred++
			case "failed":
				tl.Quality.Failed++
			}
		case session.KindHalt:
			if e.Halt != nil {
				tl.Quality.Halts[e.Halt.Cause]++
			}
		case session.KindTxLine:
			if e.TxLine != nil {
				tl.Quality.TxLines++
				if (e.TxLine.PeriodStartMs/1000/SlotSeconds)%2 == 1 {
					tl.Quality.OddTx++
				}
			}
		case session.KindBlock0:
			tl.Block0 = e.T
		case session.KindNote:
			if e.Note != "" {
				tl.Quality.Notes = append(tl.Quality.Notes, e.Note)
			}
			// Sessions from before the block0 event mark block 0 only with this
			// note, written just after the boundary slot began.
			if strings.HasPrefix(e.Note, block0NotePrefix) && block0Note.IsZero() {
				block0Note = time.Unix(floorSlot(e.T.Unix()), 0)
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
	if tl.Block0.IsZero() {
		tl.Block0 = block0Note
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

// RXCall is the call that WSJT-X's own reception reports carry: the configured call
// from the start event, else (older sessions) the base call of call (DL9ET for
// DL9ET/A).
func (tl Timeline) RXCall(call string) string {
	if tl.Primary != "" {
		return tl.Primary
	}
	return BaseCall(call)
}

// HasCalls reports whether the session recorded which call was active (a two-call
// test with 75auto); older sessions have none.
func (tl Timeline) HasCalls() bool { return len(tl.calls) > 0 }

// CallAt is the call WSJT-X reported as active at t, and the port that was requested
// for it ("" if none).
func (tl Timeline) CallAt(t time.Time) (call, port string) {
	for _, c := range tl.calls {
		if c.t.After(t) {
			break
		}
		call, port = c.call, c.port
	}
	return call, port
}

// ExpectsB reports whether the call events show a transmission on call B: B became
// active while the station transmitted. Used to decide whether a missing /P in the
// spots needs a second query.
func (tl Timeline) ExpectsB() bool {
	if tl.CallB == "" {
		return false
	}
	for _, c := range tl.calls {
		if c.call == tl.CallB && tl.TXIn(c.t, tl.End.Add(time.Second)) {
			return true
		}
	}
	return false
}

// callSide is the side (analysis.SideA/SideB as "A"/"B") of a call in a control
// run, "" for a call that is neither.
func (tl Timeline) callSide(call string) string {
	switch strings.ToUpper(call) {
	case "":
		return ""
	case tl.CallA:
		return "A"
	case tl.CallB:
		return "B"
	}
	return ""
}
