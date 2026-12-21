package export

import (
	"testing"

	"antcompare/internal/analysis"
	"antcompare/internal/session"
)

func fixtureEvents() []session.Event {
	evs := []session.Event{
		{T: at(-5), Kind: session.KindStart, Band: "40m",
			A: &session.Antenna{Port: "port3", Label: "Vertical"}, B: &session.Antenna{Port: "port6", Label: "Fan dipole"}},
		{T: at(-5), Kind: session.KindPort, Port: "port3"},
		{T: at(-5), Kind: session.KindFreq, FreqHz: 7_074_000},
		{T: at(58).Add(500 * 1e6), Kind: session.KindPort, Port: "port6"},
		{T: at(125), Kind: session.KindEnd},
	}
	for _, s := range []int64{0, 30, 60, 90} {
		evs = append(evs,
			session.Event{T: at(s).Add(300 * 1e6), Kind: session.KindTX, TX: "tx"},
			session.Event{T: at(s + 13), Kind: session.KindTX, TX: "rx"})
	}
	return evs
}

func TestBuildRunBlocksAndObs(t *testing.T) {
	spots := []HorstSpot{
		{T: base, SNR: -10, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "W1AW"},
		{T: base + 62, SNR: -4, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "W1AW"},
		{T: base + 15, SNR: -12, Locator: "JO20", SourceType: "mqtt", Band: "40m", Sender: "ON4XX", Receiver: "DL9ET"},
		{T: base + 75, SNR: -15, Locator: "", SourceType: "mqtt", Band: "40m", Sender: "ON4XX", Receiver: "DL9ET"},
		{T: base + 400, SNR: -1, SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "K1ABC"},
		{T: base, SNR: 0, SourceType: "rbn", Band: "40m", Sender: "DL9ET", Receiver: "SKIMMER"},
	}
	run, hb, st := BuildRun("r1", fixtureEvents(), spots, Options{Call: "dl9et", Loc: "JO32WE", Mode: "FT8"})
	if run.ID != "r1" || run.Band != "40m" || run.CallA != "DL9ET" || run.A.Label != "Vertical" || run.B.Port != "port6" {
		t.Fatalf("run header %+v", run)
	}
	if run.Lat == 0 || run.Lon == 0 {
		t.Fatalf("own position missing")
	}
	// port changes at 58.5: slots 0..3 on A (slot 3 ends at 60, port stable until 58.5? no: 45..58.2 stable) and 4.. on B.
	if len(run.Blocks) < 2 || run.Blocks[0].Side != analysis.SideA || run.Blocks[1].Side != analysis.SideB {
		t.Fatalf("blocks %+v", run.Blocks)
	}
	b0 := run.Blocks[0]
	if b0.Index != 0 || !b0.Start.Equal(at(0).Add(-15*1e9)) && !b0.Start.Equal(at(0)) {
		t.Errorf("block0 start %v", b0.Start)
	}
	if b0.TXSlots != 2 || b0.RXSlots < 2 {
		t.Errorf("block0 slots tx=%d rx=%d", b0.TXSlots, b0.RXSlots)
	}
	if run.Blocks[1].Index != 1 || run.Blocks[1].TXSlots != 2 {
		t.Errorf("block1 %+v", run.Blocks[1])
	}
	if len(run.Obs) != 4 || len(hb.Spots) != 4 {
		t.Fatalf("obs %d hb %d: %+v", len(run.Obs), len(hb.Spots), st)
	}
	for _, o := range run.Obs {
		if o.Block < 0 || o.Block >= len(run.Blocks) || run.Blocks[o.Block].Side != o.Side {
			t.Errorf("obs %+v not in a block of its side", o)
		}
		if o.Slot.Unix()%15 != 0 {
			t.Errorf("slot %v not aligned", o.Slot)
		}
	}
	o := run.Obs[0]
	if o.Dir != DirTX || o.Counterpart != "W1AW" || o.Side != analysis.SideA || !o.HasLoc || o.DistKm < 5000 || o.Offset != 0 {
		t.Errorf("obs0 %+v", o)
	}
	if o := run.Obs[1]; o.Side != analysis.SideB || o.Offset != 2 {
		t.Errorf("obs1 %+v", o)
	}
	if o := run.Obs[3]; o.HasLoc || o.Dir != DirRX {
		t.Errorf("obs3 %+v", o)
	}
	if st.Dropped[DirTX][DropNoSlot] != 1 || run.Dropped[DirTX][DropNoSlot] != 1 {
		t.Errorf("dropped %+v", st.Dropped)
	}
	if st.Skipped != 1 {
		t.Errorf("skipped %d", st.Skipped)
	}
}

// TestQualityNotes pins the wording of the quality lines: the report translates
// them by this exact form (report.loc.note).
func TestQualityNotes(t *testing.T) {
	got := Quality{CallChanges: 3, Deferred: 1, Failed: 0, TxLines: 40, OddTx: 20, Halts: map[string]int{"": 1, "busy": 2}}.notes()
	want := []string{
		"call changes confirmed: 3, deferred: 1, failed: 0",
		"halts of 75auto: busy 2, rule 1",
		"transmitted periods: 40, in odd slots: 20",
	}
	if len(got) != len(want) {
		t.Fatalf("notes = %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("note %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestBlocksStartAtBlock0 checks that the warm-up of an antcompare test (antenna A,
// before the block0 mark) is not counted as part of block 0, for the block0 event
// and for the note that older sessions carry instead.
func TestBlocksStartAtBlock0(t *testing.T) {
	warm := []session.Event{
		{T: at(-125), Kind: session.KindStart, Band: "40m",
			A: &session.Antenna{Port: "port3", Label: "Vertical"}, B: &session.Antenna{Port: "port6", Label: "Fan dipole"}},
		{T: at(-125), Kind: session.KindPort, Port: "port3"},
		{T: at(28).Add(500 * 1e6), Kind: session.KindPort, Port: "port6"},
		{T: at(58).Add(500 * 1e6), Kind: session.KindPort, Port: "port3"},
		{T: at(89), Kind: session.KindEnd},
	}
	for name, mark := range map[string]session.Event{
		"event": {T: at(0), Kind: session.KindBlock0},
		"note":  {T: at(0).Add(400 * 1e6), Kind: session.KindNote, Note: "block 0 starts at 12:00:00"},
	} {
		evs := append(append([]session.Event{}, warm...), mark)
		run, _, _ := BuildRun("r", evs, nil, Options{Call: "DL9ET", Loc: "JO32WE"})
		if len(run.Blocks) < 2 {
			t.Fatalf("%s: blocks %+v", name, run.Blocks)
		}
		b0, b1 := run.Blocks[0], run.Blocks[1]
		if b0.Side != analysis.SideA || !b0.Start.Equal(at(0)) || b0.RXSlots+b0.TXSlots != 2 {
			t.Errorf("%s: block 0 %+v, want 2 slots from %v", name, b0, at(0))
		}
		if b1.Side != analysis.SideB || b1.RXSlots+b1.TXSlots != 2 {
			t.Errorf("%s: block 1 %+v", name, b1)
		}
	}
}
