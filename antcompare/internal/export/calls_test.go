package export

import (
	"strings"
	"testing"
	"time"

	"antcompare/internal/analysis"
	"antcompare/internal/session"
)

func callEv(t int64, call, port string) session.Event {
	return session.Event{T: at(t), Kind: session.KindCall, Call: &session.CallEvent{Call: call, Port: port, State: session.CallActive}}
}

// twoCallEvents: A (port3) with DL9ET for slots 0 and 30; the call changes at 44 s,
// the antenna at 58.5 s; B (port6) with DL9ET/P for slots 60, 90 and 120. At 100 s a
// call event names port3 for DL9ET/P; the switch stays on port6, B's antenna.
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
	// The sender call alone gives the antenna of a TX report; its time stamp only
	// picks the slot (the latest transmission of that call at or before it).
	spots := []HorstSpot{
		spot(0, "DL9ET", "W1AW", -10),      // call A: Vertical, slot 0
		spot(60, "DL9ET/P", "W1AW", -8),    // call B: Fan dipole, slot 60
		spot(60, "DL9ET", "K1ABC", -3),     // call A stamped in the B block: still Vertical, slot 30
		spot(0, "DL9ET/P", "K1ABC", -3),    // call B before any B transmission: dropped
		spot(120, "DL9ET/P", "W1AW", -5),   // call B, switch on B's antenna: Fan dipole
		spot(75, "ON4XX", "DL9ET", -12),    // RX: the receiver stays the configured call
		spot(75, "ON4XX", "DL9ET/P", -12),  // RX spot of the second call is accepted too
		spot(30, "DL9ET", "W1AW", -9),      // call A: Vertical
		spot(90, "DL9ET/P", "VK2XX", -20),  // call B: Fan dipole
		spot(155, "DL9ET/P", "VK2XX", -20), // late report of call B: Fan dipole, slot 120
	}
	run, hb, st := BuildRun("r", twoCallEvents(""), spots, Options{Call: "DL9ET", CallB: "dl9et/p", Loc: "JO32WE", Mode: "FT8"})
	if st.Kept[DirTX]["Vertical"] != 3 || st.Kept[DirTX]["Fan dipole"] != 4 {
		t.Errorf("kept %+v", st.Kept)
	}
	if len(st.Dropped[DirTX]) != 1 || st.Dropped[DirTX][DropNoCallTX] != 1 {
		t.Errorf("dropped %+v", st.Dropped)
	}
	slots := map[string]int64{}
	for _, o := range run.Obs {
		if o.Dir == DirTX {
			slots[o.Counterpart+" "+o.Call+" "+o.Side] = o.Slot.Unix() - base
		}
	}
	if slots["K1ABC DL9ET A"] != 30 || slots["VK2XX DL9ET/P B"] != 120 {
		t.Errorf("slots %v", slots)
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
	if st.Kept[DirTX]["Vertical"] != 2 || st.Kept[DirTX]["Fan dipole"] != 1 || len(st.Dropped[DirTX]) != 0 {
		t.Errorf("kept %+v dropped %+v", st.Kept, st.Dropped)
	}
	sides := map[string]int{}
	for _, b := range run.Blocks {
		sides[b.Side]++
	}
	if sides[analysis.SideA] == 0 || sides[analysis.SideB] == 0 {
		t.Errorf("blocks %+v", run.Blocks)
	}
	for _, o := range run.Obs {
		if (o.Side == analysis.SideA) != (o.Call == "DL9ET") {
			t.Errorf("obs %+v", o)
		}
	}
}

// With test calls DL9ET/A and DL9ET/B, WSJT-X still reports what it hears under the
// configured call DL9ET: those RX spots count. TX spots of plain DL9ET (regular
// operation) do not.
func TestTestCallsKeepRXOfConfiguredCall(t *testing.T) {
	evs := twoCallEvents("")
	for i := range evs {
		e := &evs[i]
		ren := map[string]string{"DL9ET": "DL9ET/A", "DL9ET/P": "DL9ET/B"}
		if e.Kind == session.KindStart {
			e.CallA, e.CallB = ren[e.CallA], ren[e.CallB]
		}
		if e.Call != nil {
			c := *e.Call
			c.Call = ren[c.Call]
			e.Call = &c
		}
	}
	spots := []HorstSpot{
		spot(75, "ON4XX", "DL9ET", -12), // RX in a B slot
		spot(15, "OK1XX", "DL9ET", -7),  // RX in an A slot
		spot(0, "DL9ET/A", "W1AW", -10), // TX call A
		spot(60, "DL9ET/B", "W1AW", -8), // TX call B
		spot(30, "DL9ET", "K1ABC", -3),  // TX of the configured call: not a test call
	}
	_, _, st := BuildRun("r", evs, spots, Options{Call: "DL9ET/A", CallB: "DL9ET/B", Loc: "JO32WE"})
	if st.Kept[DirRX]["Vertical"] != 1 || st.Kept[DirRX]["Fan dipole"] != 1 {
		t.Errorf("rx kept %+v dropped %+v", st.Kept[DirRX], st.Dropped)
	}
	if st.Kept[DirTX]["Vertical"] != 1 || st.Kept[DirTX]["Fan dipole"] != 1 || st.Skipped != 1 {
		t.Errorf("tx kept %+v skipped %d", st.Kept[DirTX], st.Skipped)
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

// renameCalls gives twoCallEvents other calls, a configured call and an optional
// one-call layout (call B events become call A).
func renameCalls(evs []session.Event, a, b, primary string) []session.Event {
	ren := map[string]string{"DL9ET": a, "DL9ET/P": b}
	if b == "" {
		ren["DL9ET/P"] = a
	}
	out := append([]session.Event(nil), evs...)
	for i := range out {
		e := &out[i]
		if e.Kind == session.KindStart {
			e.CallA, e.CallB, e.Primary = a, b, primary
		}
		if e.Call != nil {
			c := *e.Call
			c.Call = ren[c.Call]
			e.Call = &c
		}
	}
	return out
}

// A one-call test also switches WSJT-X to call A, and its RX reports still carry the
// configured call.
func TestOneCallTestKeepsRXOfConfiguredCall(t *testing.T) {
	evs := renameCalls(twoCallEvents(""), "DL9ET/A", "", "DL9ET")
	spots := []HorstSpot{spot(75, "ON4XX", "DL9ET", -12), spot(15, "OK1XX", "DL9ET", -7)}
	_, _, st := BuildRun("r", evs, spots, Options{Call: "DL9ET/A", Loc: "JO32WE"})
	if st.Kept[DirRX]["Vertical"] != 1 || st.Kept[DirRX]["Fan dipole"] != 1 {
		t.Errorf("rx kept %+v skipped %d dropped %+v", st.Kept[DirRX], st.Skipped, st.Dropped)
	}
}

// The RX call is the configured call recorded in the start event, also when it is
// not the base call of call A.
func TestRXCallFromStartEvent(t *testing.T) {
	evs := renameCalls(twoCallEvents(""), "DL9ET/A", "DL9ET/B", "DL9ET/P")
	spots := []HorstSpot{spot(75, "ON4XX", "DL9ET/P", -12), spot(15, "OK1XX", "DL9ET", -7)}
	_, _, st := BuildRun("r", evs, spots, Options{Call: "DL9ET/A", CallB: "DL9ET/B", Loc: "JO32WE"})
	if st.Kept[DirRX]["Fan dipole"] != 1 || st.Kept[DirRX]["Vertical"] != 0 || st.Skipped != 1 {
		t.Errorf("rx kept %+v skipped %d", st.Kept[DirRX], st.Skipped)
	}
}

func TestQueryCalls(t *testing.T) {
	cases := []struct {
		evs        []session.Event
		a, b, want string
	}{
		{renameCalls(twoCallEvents(""), "DL9ET/A", "DL9ET/B", "DL9ET"), "DL9ET/A", "DL9ET/B", "DL9ET/A,DL9ET/B"},
		{renameCalls(twoCallEvents(""), "DL9ET/A", "DL9ET/B", "DL9ET/P"), "DL9ET/A", "DL9ET/B", "DL9ET/A,DL9ET/B,DL9ET/P"},
		{renameCalls(twoCallEvents(""), "DL9ET/A", "", "DL9ET/P"), "DL9ET/A", "", "DL9ET/A,,DL9ET/P"},
		{renameCalls(twoCallEvents(""), "DL9ET/A", "", ""), "DL9ET/A", "", "DL9ET/A"},
		{fixtureEvents(), "DL9ET", "", "DL9ET"},
	}
	for i, c := range cases {
		if got := strings.Join(QueryCalls(NewTimeline(c.evs), c.a, c.b), ","); got != c.want {
			t.Errorf("case %d: %s, want %s", i, got, c.want)
		}
	}
}

// The configured call is call A (DL9ET on antenna A, DL9ET/P on antenna B). After the
// test the station transmits under DL9ET again, so a TX report stamped more than 20 s
// after the end of the test is dropped. The limit is the same for both calls.
func TestConfiguredCallAsCallA(t *testing.T) {
	evs := twoCallEvents("")
	evs[0].Primary = "DL9ET"
	spots := []HorstSpot{
		spot(30, "DL9ET", "W1AW", -9),     // test slot 30: Vertical
		spot(150, "DL9ET", "K1ABC", -3),   // 10 s after the end (140 s): Vertical, slot 30
		spot(150, "DL9ET/P", "VK2XX", -5), // 10 s after the end: Fan dipole, slot 120
		spot(170, "DL9ET", "K1ABC", -3),   // 30 s after the end: dropped
		spot(170, "DL9ET/P", "VK2XX", -5), // 30 s after the end: dropped too
		spot(175, "ON4XX", "DL9ET", -12),  // RX after the end: no slot
	}
	_, _, st := BuildRun("r", evs, spots, Options{Call: "DL9ET", CallB: "DL9ET/P", Loc: "JO32WE"})
	if st.Kept[DirTX]["Vertical"] != 2 || st.Kept[DirTX]["Fan dipole"] != 1 {
		t.Errorf("tx kept %+v", st.Kept[DirTX])
	}
	if st.Dropped[DirTX][DropAfterEnd] != 2 {
		t.Errorf("dropped %+v", st.Dropped)
	}
	if st.Kept[DirRX]["Vertical"]+st.Kept[DirRX]["Fan dipole"] != 0 {
		t.Errorf("rx kept %+v", st.Kept[DirRX])
	}
	if got := strings.Join(QueryCalls(NewTimeline(evs), "DL9ET", "DL9ET/P"), ","); got != "DL9ET,DL9ET/P" {
		t.Errorf("query calls %s", got)
	}
}
