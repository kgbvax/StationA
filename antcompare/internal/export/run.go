package export

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/session"
)

// slotSignal is the part of a slot in which the FT8 audio runs; the port must be
// stable over it (same value LabelSpot uses).
const slotSignal = 13200 * time.Millisecond

// BuildRun labels the spots of one session like Build and also returns the analysis
// input: the antenna blocks and one Obs per labelled spot. id becomes Run.ID.
// Run.CallA is o.Call and Run.CallB is o.CallB; one-call runs have no CallB. In a
// two-call test every block carries the call that was active in it.
func BuildRun(id string, evs []session.Event, spots []HorstSpot, o Options) (analysis.Run, HBFile, Stats) {
	tl := NewTimeline(evs)
	call := strings.ToUpper(o.Call)
	run := analysis.Run{
		ID: id, Band: tl.Band, Loc: strings.ToUpper(o.Loc),
		A:     analysis.Antenna{Port: tl.A.Port, Label: tl.A.Label},
		B:     analysis.Antenna{Port: tl.B.Port, Label: tl.B.Label},
		CallA: call, CallB: strings.ToUpper(o.CallB), Control: tl.Control,
		Start: tl.Start, End: tl.End,
		Blocks: blocksOf(tl),
		Notes:  tl.Quality.notes(),
	}
	lat, lon, haveOwn := LocatorLatLon(o.Loc)
	if haveOwn {
		run.Lat, run.Lon = lat, lon
	}
	blockAt := func(slot time.Time) int {
		for i, b := range run.Blocks {
			if !slot.Before(b.Start) && slot.Before(b.End) {
				return i
			}
		}
		return -1
	}
	hb, st := buildLabelled(tl, spots, o, func(l labelled) bool {
		bi := blockAt(l.Slot)
		if bi < 0 {
			return false
		}
		side := analysis.SideB
		if l.Port == tl.A.Port {
			side = analysis.SideA
		}
		if tl.Control == "calls" && tl.HasCalls() {
			side = tl.callSide(callAtSlot(tl, l.Slot))
		}
		if side != run.Blocks[bi].Side {
			return false
		}
		ob := analysis.Obs{
			Dir: l.Dir, Counterpart: strings.ToUpper(l.Other), Side: side, Call: l.Call,
			Block: bi, Slot: l.Slot, SNR: l.Spot.SNR, Locator: l.Spot.Locator,
			Offset: float64(l.Spot.T - l.Slot.Unix()),
		}
		if l.Decode {
			ob.Source, ob.Offset = analysis.SourceDecode, 0
		}
		if la, lo, ok := LocatorLatLon(l.Spot.Locator); ok {
			ob.HasLoc, ob.Lat, ob.Lon = true, la, lo
			if haveOwn {
				ob.DistKm, ob.AzDeg = DistAz(lat, lon, la, lo)
			}
		}
		run.Obs = append(run.Obs, ob)
		return true
	})
	run.Dropped = st.Dropped
	run.RXSource = st.RXSource
	for _, ob := range run.Obs {
		if ob.Source == analysis.SourceDecode {
			run.RXDecodes++
		}
	}
	run.Notes = append(run.Notes, analysis.RXSourceText(run.RXSource, run.RXDecodes))
	if st.RXNote != "" {
		run.Notes = append(run.Notes, "75auto decodes not used: "+st.RXNote)
	}
	return run, hb, st
}

// notes turns the counts into the data-quality lines of the report.
func (q Quality) notes() []string {
	var out []string
	if q.CallChanges > 0 {
		out = append(out, fmt.Sprintf("call changes confirmed: %d, deferred: %d, failed: %d", q.CallChanges, q.Deferred, q.Failed))
	}
	if len(q.Halts) > 0 {
		var parts []string
		for c, n := range q.Halts {
			if c == "" {
				c = "rule"
			}
			parts = append(parts, fmt.Sprintf("%s %d", c, n))
		}
		sort.Strings(parts)
		out = append(out, "halts of 75auto: "+strings.Join(parts, ", "))
	}
	if q.TxLines > 0 {
		out = append(out, fmt.Sprintf("transmitted periods: %d, in odd slots: %d", q.TxLines, q.OddTx))
	}
	return append(out, q.Notes...)
}

// blocksOf cuts the run into maximal runs of slots with one stable A or B port. A slot
// belongs to a block when the port is stable over [S, S+13.2 s]; any other slot ends
// the current block. In an antcompare test the blocks begin at Block0: the warm-up
// before it is no block, so block 0 is as long as the others.
func blocksOf(tl Timeline) []analysis.Block {
	var out []analysis.Block
	if tl.A.Port == "" {
		return out
	}
	var cur *analysis.Block
	callFromTX := false // cur.Call comes from a TX slot (the call of the transmissions)
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur, callFromTX = nil, false
		}
	}
	from0 := tl.Start
	if tl.Block0.After(from0) {
		from0 = tl.Block0
	}
	first := floorSlot(from0.Unix())
	if first < from0.Unix() {
		first += SlotSeconds
	}
	for s := first; !time.Unix(s, 0).After(tl.End); s += SlotSeconds {
		from := time.Unix(s, 0)
		port := tl.StablePort(from, from.Add(slotSignal))
		var side string
		switch {
		case port == "":
		case tl.Control == "calls" && tl.HasCalls():
			// The antenna stays on A; the call decides the side.
			if port == tl.A.Port {
				side = tl.callSide(callAtSlot(tl, from))
			}
		case port == tl.A.Port:
			side = analysis.SideA
		case port == tl.B.Port:
			side = analysis.SideB
		}
		if side == "" {
			flush()
			continue
		}
		if cur != nil && cur.Side != side {
			flush()
		}
		if cur == nil {
			cur = &analysis.Block{Index: len(out), Side: side, Start: from}
		}
		cur.End = from.Add(SlotSeconds * time.Second)
		if tl.TXIn(from, from.Add(SlotSeconds*time.Second)) {
			cur.TXSlots++
			if !callFromTX {
				cur.Call = callAtSlot(tl, from)
				callFromTX = true
			}
		} else {
			cur.RXSlots++
			if cur.Call == "" {
				cur.Call = callAtSlot(tl, from)
			}
		}
	}
	flush()
	return out
}
