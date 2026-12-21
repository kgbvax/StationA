package session

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Files of earlier runs have none of the new fields and still read.
func TestOldFilesStillRead(t *testing.T) {
	old := `{"t":"2026-11-30T19:05:00Z","kind":"start","band":"40m","a":{"port":"port3","label":"Vertical"},"b":{"port":"port6","label":"Fan dipole"},"restore":"port3","block":20}
{"t":"2026-11-30T19:05:01Z","kind":"port","port":"port3"}
{"t":"2026-11-30T19:05:02Z","kind":"tx","tx":"tx"}
{"t":"2026-11-30T19:05:03Z","kind":"end"}
`
	evs, err := ReadBytes([]byte(old))
	if err != nil || len(evs) != 4 {
		t.Fatalf("%v %d", err, len(evs))
	}
	if e := evs[0]; e.CallA != "" || e.AutoOp != nil || e.Call != nil || e.Note != "" || e.Block != 20 {
		t.Errorf("start %+v", e)
	}
}

func TestNewKindsRoundTripAndStayOutOfOldEvents(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	w, err := Create(dir + "/s.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Event{
		{T: now, Kind: KindPort, Port: "port3"},
		{T: now, Kind: KindAutoOp, AutoOp: &AutoOpEvent{Online: true, Session: "running", PresenceEndMs: 5}},
		{T: now, Kind: KindCmdResult, Cmd: &CmdEvent{CmdID: "ab", Action: "my_call", Result: "refused", Reason: "not allowed"}},
		{T: now, Kind: KindCallReq, Call: &CallEvent{Call: "DL9ET/P", Port: "port6"}},
		{T: now, Kind: KindCall, Call: &CallEvent{Call: "DL9ET/P", Port: "port6", State: CallActive}},
		{T: now, Kind: KindTxLine, TxLine: &TxLineEvent{PeriodStartMs: 1796000430000, Text: "CQ DL9ET JO32"}},
		{T: now, Kind: KindHalt, Halt: &HaltEvent{ID: 3, Action: "halt", Cause: "call"}},
		{T: now, Kind: KindNote, Note: "hello"},
		{T: now, Kind: KindPower, Power: &PowerEvent{Watts: 50}},
	} {
		if err := w.Write(e); err != nil {
			t.Fatal(err)
		}
	}
	w.Close()
	b, _ := readAll(dir + "/s.jsonl")
	first := strings.SplitN(string(b), "\n", 2)[0]
	for _, banned := range []string{"autoop", "cmd_result", `"call"`, "txline", "halt", "note", "power", "call_a"} {
		if strings.Contains(first, banned) {
			t.Errorf("an old-style event carries %q: %s", banned, first)
		}
	}
	evs, err := ReadBytes(b)
	if err != nil || len(evs) != 9 {
		t.Fatalf("%v %d", err, len(evs))
	}
	if evs[1].AutoOp == nil || !evs[1].AutoOp.Online || evs[2].Cmd.Reason != "not allowed" || evs[4].Call.State != CallActive ||
		evs[5].TxLine.Text != "CQ DL9ET JO32" || evs[6].Halt.Cause != "call" || evs[7].Note != "hello" || evs[8].Power.Watts != 50 {
		t.Errorf("round trip %+v", evs)
	}
}

// A last line cut off by a crash is dropped; the events before it still read.
func TestTornLastLineDropped(t *testing.T) {
	in := `{"t":"2026-11-30T19:05:00Z","kind":"start","band":"40m"}
{"t":"2026-11-30T19:05:01Z","kind":"port","port":"port3"}
{"t":"2026-11-30T19:05:02Z","kind":"tx","t`
	evs, err := ReadBytes([]byte(in))
	if err != nil || len(evs) != 2 {
		t.Fatalf("torn last line: %v %d", err, len(evs))
	}
	// Also with a trailing newline and empty lines after the broken one.
	evs, err = ReadBytes([]byte(in + "\n\n"))
	if err != nil || len(evs) != 2 {
		t.Fatalf("torn last line + newline: %v %d", err, len(evs))
	}
}

// A broken line in the middle of the file stays an error.
func TestBrokenMiddleLineIsError(t *testing.T) {
	in := `{"t":"2026-11-30T19:05:00Z","kind":"start","band":"40m"}
{"t":"2026-11-30T19:05:01Z","kind":"po
{"t":"2026-11-30T19:05:02Z","kind":"end"}
`
	if _, err := ReadBytes([]byte(in)); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("want line 2 error, got %v", err)
	}
}

// CreateNew refuses an existing file, so two runs never share one session file.
func TestCreateNewRefusesExisting(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	w, err := CreateNew(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	if _, err := CreateNew(p); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("want exists error, got %v", err)
	}
}
