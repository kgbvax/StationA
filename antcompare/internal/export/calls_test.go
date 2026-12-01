package export

import (
	"testing"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/session"
)

func callEv(t int64, call, port string) session.Event {
	return session.Event{T: at(t), Kind: session.KindCall, Call: &session.CallEvent{Call: call, Port: port, State: session.CallActive}}
}

// twoCallEvents: A (port3) with DL9ET for slots 0 and 30; the call changes at 44 s,
// the antenna at 58.5 s; B (port6) with DL9ET/P for slots 60 and 90. At 100 s the
// call events claim DL9ET/P belongs on port3 while the switch sits on port6 (slot 120).
func twoCallEvents(control string) []session.Event {
	evs := []session.Event{
		{T: at(-5), Kind: session.KindStart, Band: "40m", CallA: "DL9ET", CallB: "DL9ET/P", Control: control,
			A: &session.Antenna{Port: "port3", Label: "Vertical"}, B: &session.Antenna{Port: "port6", Label: "Fan dipole"}},
		{T: at(-5), Kind: session.KindPort, Port: "port3"},
		{T: at(-5), Kind: session.KindFreq, FreqHz: 7_074_000},
		callEv(-5, "DL9ET", "port3"),
		callEv(44, "DL9ET/P", "port3"), // the DE call changed, the old port still stands
		callEv(45, "DL9ET/P", "port6"),
		{T: at(58).Add(500 * time.Millisecond), Kind: session.KindPort, Port: "port6"},
		callEv(100, "DL9ET/P", "port3"), // a mapping that disagrees with the switch
		{T: at(140), Kind: session.KindEnd},
	}
	if control == "calls" {
		// The antenna stays on port3; only the calls alternate.
		evs = []session.Event{evs[0], evs[1], evs[2], callEv(-5, "DL9ET", "port3"), callEv(45, "DL9ET/P", "port3"), {T: at(140), Kind: session.KindEnd}}
	}
	for _, s := range []int64{0, 30, 60, 90, 120} {
		evs = append(evs,
			session.Event{T: at(s).Add(300 * time.Millisecond), Kind: session.KindTX, TX: "tx"},
			session.Event{T: at(s + 13), Kind: session.KindTX, TX: "rx"})
	}
	return evs
}

func spot(t int64, sender, receiver string, snr int) HorstSpot {
	return HorstSpot{T: base + t, SNR: snr, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: sender, Receiver: receiver}
}

func TestCallsFirstLabelling(t *testing.T) {
	spots := []HorstSpot{
		spot(0, "DL9ET", "W1AW", -10),      // call A in an A slot: kept, Vertical
		spot(60, "DL9ET/P", "W1AW", -8),    // call B in a B slot: kept, Fan dipole
		spot(60, "DL9ET", "K1ABC", -3),     // the old call in a B slot: not active
		spot(0, "DL9ET/P", "K1ABC", -3),    // B call in an A slot
		spot(120, "DL9ET/P", "W1AW", -5),   // call says port3, switch says port6
		spot(75, "ON4XX", "DL9ET", -12),    // RX: the receiver stays the configured call
		spot(75, "ON4XX", "DL9ET/P", -12),  // RX spot of the second call is accepted too
		spot(30, "DL9ET", "W1AW", -9),      // another kept A spot
		spot(90, "DL9ET/P", "VK2XX", -20),  // kept B
		spot(200, "DL9ET/P", "VK2XX", -20), // after the run
	}
	run, hb, st := BuildRun("r", twoCallEvents(""), spots, Options{Call: "DL9ET", CallB: "dl9et/p", Loc: "JO32WE", Mode: "FT8"})
	if st.Kept[DirTX]["Vertical"] != 2 || st.Kept[DirTX]["Fan dipole"] != 2 {
		t.Errorf("kept %+v", st.Kept)
	}
	if st.Dropped[DirTX][DropCallNotActive] != 2 {
		t.Errorf("not active: %+v", st.Dropped)
	}
	if st.Dropped[DirTX][DropCallPort] != 1 {
		t.Errorf("disagree: %+v", st.Dropped)
	}
	if st.Dropped[DirTX][DropNoSlot] != 1 {
		t.Errorf("no slot: %+v", st.Dropped)
	}
	if st.Kept[DirRX]["Fan dipole"] != 2 {
		t.Errorf("rx kept %+v", st.Kept[DirRX])
	}
	if run.CallA != "DL9ET" || run.CallB != "DL9ET/P" {
		t.Errorf("calls %q %q", run.CallA, run.CallB)
	}
	// HB9HIT rows carry the two real calls and each spot its own call.
	if hb.Form.Rows[0].C != "DL9ET" || hb.Form.Rows[1].C != "DL9ET/P" || hb.Form.Rows[1].A != "Fan dipole" {
		t.Errorf("rows %+v", hb.Form.Rows)
	}
	for _, s := range hb.Spots {
		if s.Dir == DirTX && s.Antenna == "Fan dipole" && s.RX != "DL9ET/P" {
			t.Errorf("spot %+v", s)
		}
	}
	// Blocks carry the call of their transmissions; observations the call of the spot.
	var callsOfBlocks []string
	for _, b := range run.Blocks {
		callsOfBlocks = append(callsOfBlocks, b.Side+":"+b.Call)
	}
	if len(run.Blocks) < 2 || run.Blocks[0].Call != "DL9ET" || run.Blocks[len(run.Blocks)-1].Call != "DL9ET/P" {
		t.Errorf("blocks %v", callsOfBlocks)
	}
	for _, o := range run.Obs {
		if o.Dir == DirTX && ((o.Side == analysis.SideA) != (o.Call == "DL9ET")) {
			t.Errorf("obs %+v", o)
		}
	}
	if len(run.Notes) == 0 {
		t.Error("no data-quality notes")
	}
}

// Without call events (a one-call session) nothing changes: the call check is off.
func TestOneCallSessionIgnoresTheCallCheck(t *testing.T) {
	_, _, st := BuildRun("r", fixtureEvents(), []HorstSpot{spot(0, "DL9ET", "W1AW", -10)}, Options{Call: "DL9ET", Loc: "JO32WE"})
	if st.Kept[DirTX]["Vertical"] != 1 {
		t.Errorf("%+v", st)
	}
}

func TestControlRunLabelsByCall(t *testing.T) {
	spots := []HorstSpot{spot(0, "DL9ET", "W1AW", -10), spot(60, "DL9ET/P", "W1AW", -8), spot(60, "DL9ET", "K1ABC", -3)}
	run, _, st := BuildRun("r", twoCallEvents("calls"), spots, Options{Call: "DL9ET", CallB: "DL9ET/P", Loc: "JO32WE"})
	if st.Kept[DirTX]["Vertical"] != 1 || st.Kept[DirTX]["Fan dipole"] != 1 || st.Dropped[DirTX][DropCallNotActive] != 1 {
		t.Errorf("kept %+v dropped %+v", st.Kept, st.Dropped)
	}
	sides := map[string]int{}
	for _, b := range run.Blocks {
		sides[b.Side]++
	}
	if sides[analysis.SideA] == 0 || sides[analysis.SideB] == 0 {
		t.Errorf("blocks %+v", run.Blocks)
	}
	if len(run.Obs) != 2 || run.Obs[0].Side == run.Obs[1].Side {
		t.Errorf("obs %+v", run.Obs)
	}
}

func TestTimelineExpectsB(t *testing.T) {
	tl := NewTimeline(twoCallEvents(""))
	if !tl.ExpectsB() || !tl.HasCalls() {
		t.Error("B transmitted but not expected")
	}
	if c, p := tl.CallAt(at(44)); c != "DL9ET/P" || p != "port3" {
		t.Errorf("at 44: %s %s", c, p)
	}
	if c, p := tl.CallAt(at(70)); c != "DL9ET/P" || p != "port6" {
		t.Errorf("at 70: %s %s", c, p)
	}
	if NewTimeline(fixtureEvents()).ExpectsB() {
		t.Error("one-call session expects B")
	}
}
