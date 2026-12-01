package export

import (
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
// Run.CallA is o.Call; one-call runs have no CallB.
func BuildRun(id string, evs []session.Event, spots []HorstSpot, o Options) (analysis.Run, HBFile, Stats) {
	tl := NewTimeline(evs)
	call := strings.ToUpper(o.Call)
	run := analysis.Run{
		ID: id, Band: tl.Band, Loc: strings.ToUpper(o.Loc),
		A:     analysis.Antenna{Port: tl.A.Port, Label: tl.A.Label},
		B:     analysis.Antenna{Port: tl.B.Port, Label: tl.B.Label},
		CallA: call, // TODO(part 4): per-block calls and CallB from call events
		Start: tl.Start, End: tl.End,
		Blocks: blocksOf(tl),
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
		if side != run.Blocks[bi].Side {
			return false
		}
		ob := analysis.Obs{
			Dir: l.Dir, Counterpart: strings.ToUpper(l.Other), Side: side,
			Block: bi, Slot: l.Slot, SNR: l.Spot.SNR, Locator: l.Spot.Locator,
			Offset: float64(l.Spot.T - l.Slot.Unix()),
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
	return run, hb, st
}

// blocksOf cuts the run into maximal runs of slots with one stable A or B port. A slot
// belongs to a block when the port is stable over [S, S+13.2 s]; any other slot ends
// the current block.
func blocksOf(tl Timeline) []analysis.Block {
	var out []analysis.Block
	if tl.A.Port == "" {
		return out
	}
	var cur *analysis.Block
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	first := floorSlot(tl.Start.Unix())
	if first < tl.Start.Unix() {
		first += SlotSeconds
	}
	for s := first; !time.Unix(s, 0).After(tl.End); s += SlotSeconds {
		from := time.Unix(s, 0)
		port := tl.StablePort(from, from.Add(slotSignal))
		var side string
		switch {
		case port == "":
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
		if tl.TXIn(from, cur.End) {
			cur.TXSlots++
		} else {
			cur.RXSlots++
		}
	}
	flush()
	return out
}
