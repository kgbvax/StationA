package mqtt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"antennaselect/internal/reconcile"
)

func chooseMsg(band, port string) fakeMessage {
	return fakeMessage{
		topic:   "muehle/hf/antenna-select/cmd",
		payload: []byte(`{"choose":{"band":"` + band + `","port":"` + port + `"}}`),
	}
}

// lastSelect returns the port of the last ant-switch select, "" if none.
func lastSelectPort(t *testing.T, cmds []recordedMsg) string {
	t.Helper()
	if len(cmds) == 0 {
		return ""
	}
	var p struct{ Select string }
	if err := json.Unmarshal(cmds[len(cmds)-1].payload, &p); err != nil {
		t.Fatalf("unmarshal select: %v", err)
	}
	return p.Select
}

// lastBandChoice returns /state.band_choice of the last published /state.
func lastBandChoice(t *testing.T) *bandChoiceState {
	t.Helper()
	var last []byte
	for _, m := range lastIdleRecord() {
		if m.topic == "muehle/hf/antenna-select/state" {
			last = m.payload
		}
	}
	var st statePayload
	if err := json.Unmarshal(last, &st); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	return st.BandChoice
}

// TestBandChoice: on 40m the vertical (port3) is the default; a choose moves the
// switch to the fan dipole (port6), survives a band change and a restart (the
// stored file), and never leaks to another band. A bad choose is dropped, and a
// choose is never read as a release of a hold.
func TestBandChoice(t *testing.T) {
	dir := t.TempDir()
	c, antSwitchCmds, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.cfg.WiringMap["port3"] = "vertical"
	c.cfg.BandPolicy.Bands = map[string][]string{"ultrabeam": {"20m"}, "vertical": {"40m"}, "fan-dipole": {"80m"}}
	c.cfg.BandPolicy.Alternates = map[string][]string{"40m": {"fan-dipole"}}
	c.cfg.StateDir = dir
	c.rec = reconcile.New(c.cfg)

	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "40m"))
	drain()
	if got := lastSelectPort(t, antSwitchCmds()); got != "port3" {
		t.Fatalf("40m default: select %q, want port3", got)
	}
	if bc := lastBandChoice(t); bc == nil || bc.Selected != "port3" || len(bc.Options) != 2 {
		t.Fatalf("40m default: band_choice %+v, want selected port3 of 2 options", bc)
	}

	c.onOperatorCmd(nil, chooseMsg("40m", "port4")) // not an option on 40m
	c.onOperatorCmd(nil, chooseMsg("20m", "port6")) // 20m has no choice
	drain()
	if len(c.in.BandChoice) != 0 {
		t.Fatalf("bad choose accepted: %v", c.in.BandChoice)
	}

	c.onOperatorCmd(nil, chooseMsg("40m", "port6"))
	drain()
	if got := lastSelectPort(t, antSwitchCmds()); got != "port6" {
		t.Fatalf("after choose: select %q, want port6", got)
	}
	if bc := lastBandChoice(t); bc == nil || bc.Selected != "port6" {
		t.Fatalf("after choose: band_choice %+v, want selected port6", bc)
	}
	if b, err := os.ReadFile(filepath.Join(dir, choiceFile)); err != nil || string(b) != `{"40m":"port6"}` {
		t.Fatalf("stored file = %q, %v", b, err)
	}

	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	if got := lastSelectPort(t, antSwitchCmds()); got != "port4" {
		t.Fatalf("20m: select %q, want port4", got)
	}
	if bc := lastBandChoice(t); bc != nil {
		t.Fatalf("20m: band_choice %+v, want none", bc)
	}
	c.onRadioState(nil, radioStateMsg(true, "40m"))
	drain()
	if got := lastSelectPort(t, antSwitchCmds()); got != "port6" {
		t.Fatalf("back on 40m: select %q, want port6", got)
	}

	// A choose does not release a hold.
	c.onOperatorCmd(nil, operatorHoldMsg("port1"))
	c.onOperatorCmd(nil, chooseMsg("40m", "port3"))
	drain()
	if c.in.OperatorRequest != "port1" {
		t.Fatalf("choose released the hold: OperatorRequest=%q", c.in.OperatorRequest)
	}

	if got := loadChoices(dir); got["40m"] != "port3" {
		t.Fatalf("reload: %v, want 40m=port3", got)
	}
}

func TestLoadChoicesBadFile(t *testing.T) {
	dir := t.TempDir()
	if got := loadChoices(dir); got != nil {
		t.Errorf("missing file: %v, want nil", got)
	}
	os.WriteFile(filepath.Join(dir, choiceFile), []byte("{"), 0o600)
	if got := loadChoices(dir); got != nil {
		t.Errorf("bad file: %v, want nil", got)
	}
	if got := loadChoices(""); got != nil {
		t.Errorf("no dir: %v, want nil", got)
	}
}
