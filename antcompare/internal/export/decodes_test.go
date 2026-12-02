package export

import (
	"strings"
	"testing"

	"antcompare/internal/analysis"
	"antcompare/internal/decodes"
	"antcompare/internal/session"
)

func dec(slot int64, msg string, snr int) decodes.Decode {
	s, g := decodes.Parse(msg)
	return decodes.Decode{Slot: at(slot), SNR: snr, Message: msg, Sender: s, Grid: g, DialHz: 7_074_000}
}

func TestDecodesLabelExactSlots(t *testing.T) {
	// fixtureEvents: TX in slots 0, 30, 60, 90; port3 (A) until 58.5 s, then port6 (B).
	// The port flips back to port3 at 110 s: slot 105 is a switching slot.
	evs := append(fixtureEvents(), session.Event{T: at(110), Kind: session.KindPort, Port: "port3"})
	ds := []decodes.Decode{
		dec(15, "CQ K1ABC FN42", -10),  // A
		dec(15, "W1AW ON4XX -05", -3),  // A, locator from the PSK Reporter RX spot
		dec(45, "CQ K1ABC FN42", -12),  // A (port stable until 58.5 > 45+13.2)
		dec(30, "CQ G4XYZ IO91", -1),   // own TX slot
		dec(75, "CQ K1ABC FN42", -6),   // B
		dec(75, "W1AW ON4XX RR73", -1), // B
		dec(105, "CQ G4XYZ IO91", -2),  // switching slot
		dec(300, "CQ G4XYZ IO91", -2),  // after the run
		dec(75, "W1AW DL9ET JO32", 0),  // own call: not a counterpart
	}
	other := dec(75, "CQ K9ABC EN50", -9)
	other.DialHz = 14_074_000
	lowConf := dec(15, "CQ K2ABC FN31", -20)
	lowConf.LowConf = true
	ds = append(ds, other,
		dec(75, "EI3JCB K1ABC RR73", -6), // K1ABC a second time in the period (multi-stream)
		lowConf)
	spots := []HorstSpot{
		{T: base, SNR: -10, Locator: "FN31pr", SourceType: "mqtt", Band: "40m", Sender: "DL9ET", Receiver: "W1AW"},
		{T: base + 15, SNR: -12, Locator: "JO20", SourceType: "mqtt", Band: "40m", Sender: "ON4XX", Receiver: "DL9ET"},
	}
	run, hb, st := BuildRun("r", evs, spots, Options{Call: "DL9ET", Loc: "JO32WE", Mode: "FT8", RXDecodes: ds})
	if st.RXSource != RXFromDecodes || run.RXSource != analysis.RXDecodes || st.PSKRXUnused != 1 || st.OwnDecodes != 1 || st.Decodes != 11 {
		t.Fatalf("stats %+v", st)
	}
	if st.Kept[DirRX]["Vertical"] != 3 || st.Kept[DirRX]["Fan dipole"] != 2 || st.Kept[DirTX]["Vertical"] != 1 {
		t.Errorf("kept %+v", st.Kept)
	}
	want := map[string]int{DropTXSlot: 1, DropSwitching: 1, DropOutside: 1, DropOtherBand: 1, DropRepeat: 1, DropLowConf: 1}
	for r, n := range want {
		if st.Dropped[DirRX][r] != n {
			t.Errorf("dropped %q = %d, want %d (%+v)", r, st.Dropped[DirRX][r], n, st.Dropped[DirRX])
		}
	}
	if run.RXDecodes != 5 {
		t.Errorf("rx decodes %d", run.RXDecodes)
	}
	slots := map[string][]int64{}
	for _, o := range run.Obs {
		if o.Dir != DirRX {
			continue
		}
		if o.Source != analysis.SourceDecode || o.Offset != 0 || run.Blocks[o.Block].Side != o.Side {
			t.Errorf("obs %+v", o)
		}
		slots[o.Counterpart+" "+o.Side] = append(slots[o.Counterpart+" "+o.Side], o.Slot.Unix()-base)
		if o.Counterpart == "ON4XX" && o.Locator != "JO20" || o.Counterpart == "K1ABC" && (o.Locator != "FN42" || !o.HasLoc) {
			t.Errorf("locator %+v", o)
		}
	}
	if got := slots["K1ABC A"]; len(got) != 2 || got[0] != 15 || got[1] != 45 {
		t.Errorf("K1ABC on A in slots %v", got)
	}
	if got := slots["K1ABC B"]; len(got) != 1 || got[0] != 75 {
		t.Errorf("K1ABC on B in slots %v", got)
	}
	n := 0
	for _, s := range hb.Spots {
		if s.Dir == DirRX {
			n++
			if s.Src != "antcompare-75auto-decode" || s.RX != "DL9ET" {
				t.Errorf("hb spot %+v", s)
			}
		}
	}
	if n != 5 {
		t.Errorf("hb rx spots %d", n)
	}
	if !strings.Contains(strings.Join(run.Notes, "|"), "WSJT-X decodes from the 75auto recording (5 decodes in RX slots)") {
		t.Errorf("notes %v", run.Notes)
	}
}

func TestDecodesControlRunSideByCall(t *testing.T) {
	// Control run: the antenna stays on port3; DL9ET until 45 s, then DL9ET/P.
	ds := []decodes.Decode{dec(15, "CQ K1ABC FN42", -10), dec(45, "CQ K1ABC FN42", -8), dec(75, "CQ K1ABC FN42", -7)}
	run, _, st := BuildRun("r", twoCallEvents("calls"), nil, Options{Call: "DL9ET", CallB: "DL9ET/P", Loc: "JO32WE", RXDecodes: ds})
	if st.Kept[DirRX]["Vertical"] != 1 || st.Kept[DirRX]["Fan dipole"] != 2 {
		t.Errorf("kept %+v dropped %+v", st.Kept, st.Dropped)
	}
	for _, o := range run.Obs {
		if want := map[int64]string{15: analysis.SideA, 45: analysis.SideB, 75: analysis.SideB}[o.Slot.Unix()-base]; o.Side != want {
			t.Errorf("obs at %d side %s, want %s", o.Slot.Unix()-base, o.Side, want)
		}
	}
}

func TestPSKRXWithoutDecodes(t *testing.T) {
	spots := []HorstSpot{{T: base + 15, SNR: -12, Locator: "JO20", SourceType: "mqtt", Band: "40m", Sender: "ON4XX", Receiver: "DL9ET"}}
	run, _, st := BuildRun("r", fixtureEvents(), spots, Options{Call: "DL9ET", Loc: "JO32WE", RXNote: "ssh bwpc: timeout"})
	if st.RXSource != RXFromPSK || run.RXSource != analysis.RXPSK || st.Kept[DirRX]["Vertical"] != 1 || st.PSKRXUnused != 0 {
		t.Errorf("stats %+v", st)
	}
	notes := strings.Join(run.Notes, "|")
	if !strings.Contains(notes, "RX: PSK Reporter reports") || !strings.Contains(notes, "75auto decodes not used: ssh bwpc: timeout") {
		t.Errorf("notes %v", run.Notes)
	}
	var sb strings.Builder
	f, st2 := Build(NewTimeline(fixtureEvents()), spots, Options{Call: "DL9ET", RXNote: "ssh bwpc: timeout"})
	WriteSummary(&sb, NewTimeline(fixtureEvents()), f, st2)
	if !strings.Contains(sb.String(), "RX: PSK Reporter reports") || !strings.Contains(sb.String(), "75auto decodes not used: ssh bwpc: timeout") {
		t.Errorf("summary:\n%s", sb.String())
	}
}
