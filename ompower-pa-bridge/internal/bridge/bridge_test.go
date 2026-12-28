package bridge

import (
	"encoding/json"
	"errors"
	"testing"

	"ompower-pa-bridge/internal/om"

	"codeberg.org/kgbvax/stationa/shared/mqtt/memopub"
)

type nopLog struct{}

func (nopLog) Infof(string, ...any)  {}
func (nopLog) Warnf(string, ...any)  {}
func (nopLog) Errorf(string, ...any) {}
func (nopLog) Debugf(string, ...any) {}

type fakeCmd struct {
	powers []string
	modes  []string
	err    error
}

func (f *fakeCmd) SetPower(p string) error { f.powers = append(f.powers, p); return f.err }
func (f *fakeCmd) SetMode(m string) error  { f.modes = append(f.modes, m); return f.err }

func newTestBridge(writable bool, cmd Commander) (*Bridge, *memopub.Recorder) {
	pub := memopub.New()
	b := New(Config{
		Site: "muehle", Station: "hf", Slot: "pa", Location: "bauwagen", Host: "scmino",
		DeviceModel: "OM2000A+", DeviceLink: "lan", MaxPowerW: 1500,
		Bands: []string{"160m", "20m"}, ModeWritable: writable, Commander: cmd,
	}, pub, nopLog{})
	return b, pub
}

func lastJSON(t *testing.T, pub *memopub.Recorder, topic string) map[string]any {
	t.Helper()
	msgs := pub.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Topic == topic {
			if !msgs[i].Retained {
				t.Fatalf("%s not retained", topic)
			}
			var m map[string]any
			if err := json.Unmarshal(msgs[i].Payload, &m); err != nil {
				t.Fatal(err)
			}
			return m
		}
	}
	t.Fatalf("nothing published on %s", topic)
	return nil
}

func count(pub *memopub.Recorder, topic string) int {
	n := 0
	for _, m := range pub.Messages() {
		if m.Topic == topic {
			n++
		}
	}
	return n
}

func TestCanonicalStates(t *testing.T) {
	cases := []struct {
		name                      string
		st                        om.Status
		paState, mode, keyed, pwr string
	}{
		{"off", om.Status{Known: true}, "OFF", "standby", "inhibited", "off"},
		{"warmup", om.Status{Known: true, PowerOn: true, WarmupS: 90}, "WARMUP", "standby", "inhibited", "on"},
		{"standby", om.Status{Known: true, PowerOn: true}, "STANDBY", "standby", "inhibited", "on"},
		{"operate rx", om.Status{Known: true, PowerOn: true, Operate: true}, "OPR/RX", "operate", "rx", "on"},
		{"operate tx", om.Status{Known: true, PowerOn: true, Operate: true, PTT: true}, "OPR/TX", "operate", "tx", "on"},
		{"cooldown", om.Status{Known: true, Cooling: true, CooldownS: 30}, "COOLDOWN", "standby", "inhibited", "on"},
		{"hard fault", om.Status{Known: true, PowerOn: true, HardFault: true, Fault: "hard fault"}, "FAULT", "standby", "inhibited", "on"},
	}
	for _, c := range cases {
		s := Canonical(c.st)
		if s.PaState != c.paState || s.Mode != c.mode || s.Keyed != c.keyed || s.Power != c.pwr {
			t.Errorf("%s: got pa_state=%s mode=%s keyed=%s power=%s", c.name, s.PaState, s.Mode, s.Keyed, s.Power)
		}
	}
}

func TestCanonicalMetersOnlyWhileTransmitting(t *testing.T) {
	st := om.Status{Known: true, PowerOn: true, Operate: true, PTT: true, FwdW: 1000, RflW: 40, FreqKHz: 14074, TempC: 51.25}
	s := Canonical(st)
	if s.FwdPowerW != 1000 || s.RflPowerW != 40 || s.SWR != 1.5 || s.Band != "20m" || s.TempC != 51.3 {
		t.Fatalf("tx: %+v", s)
	}
	st.PTT = false
	s = Canonical(st)
	if s.FwdPowerW != 0 || s.RflPowerW != 0 || s.SWR != 0 {
		t.Fatalf("rx meters not zeroed: %+v", s)
	}
}

func TestCanonicalFault(t *testing.T) {
	s := Canonical(om.Status{Known: true, PowerOn: true, Fault: "fault FA7", Warning: "warning WG3"})
	if s.Fault != "other" || s.Error != "fault FA7" || s.Warning != "warning WG3" {
		t.Fatalf("fault: %+v", s)
	}
	s = Canonical(om.Status{Known: true})
	if s.Fault != "none" || s.Error != "" {
		t.Fatalf("no fault: %+v", s)
	}
}

func TestSWR(t *testing.T) {
	for _, c := range []struct {
		fwd, rfl int
		want     float64
	}{{0, 0, 0}, {100, 0, 1}, {1000, 40, 1.5}, {100, 100, 99}} {
		if got := swr(c.fwd, c.rfl); got != c.want {
			t.Errorf("swr(%d,%d) = %v, want %v", c.fwd, c.rfl, got, c.want)
		}
	}
}

func TestBandForKHz(t *testing.T) {
	for khz, want := range map[int]string{0: "", 1830: "160m", 14000: "20m", 14350: "20m", 9900: "gen", 50100: "6m", 145000: "unknown"} {
		if got := BandForKHz(khz); got != want {
			t.Errorf("BandForKHz(%d) = %q, want %q", khz, got, want)
		}
	}
}

func TestMetaReadOnlyByDefault(t *testing.T) {
	b, pub := newTestBridge(false, nil)
	b.PublishMeta()
	m := lastJSON(t, pub, "muehle/hf/pa/meta")
	caps := m["capabilities"].(map[string]any)
	if m["role"] != "pa" || m["link"] != "lan" || caps["band_source"] != "cat" || caps["max_power_w"] != float64(1500) {
		t.Fatalf("meta = %v", m)
	}
	for _, f := range m["expose"].(map[string]any)["fields"].([]any) {
		if fm := f.(map[string]any); fm["writable"] == true {
			t.Fatalf("field %v writable with control disabled", fm["key"])
		}
	}
}

func TestMetaModeWritable(t *testing.T) {
	b, pub := newTestBridge(true, &fakeCmd{})
	b.PublishMeta()
	m := lastJSON(t, pub, "muehle/hf/pa/meta")
	f := m["expose"].(map[string]any)["fields"].([]any)[0].(map[string]any)
	if f["key"] != "mode" || f["writable"] != true || f["command"].(map[string]any)["action"] != "set_mode" {
		t.Fatalf("mode field = %v", f)
	}
}

func TestInfoUpdatesMeta(t *testing.T) {
	b, pub := newTestBridge(false, nil)
	b.PublishMeta()
	st := om.Status{Known: true, HasInfo: true, Model: "OM2000A+", Serial: "4711", Firmware: "5.46"}
	b.HandleStatus(st)
	b.HandleStatus(st)
	if n := count(pub, "muehle/hf/pa/meta"); n != 2 {
		t.Fatalf("meta published %d times, want 2 (initial + identity change once)", n)
	}
	dev := lastJSON(t, pub, "muehle/hf/pa/meta")["device"].(map[string]any)
	if dev["serial"] != "4711" || dev["firmware"] != "5.46" {
		t.Fatalf("device = %v", dev)
	}
}

func TestStateDedupAndTx(t *testing.T) {
	b, pub := newTestBridge(false, nil)
	idle := om.Status{Known: true, PowerOn: true, Operate: true}
	b.HandleStatus(idle)
	b.HandleStatus(idle)
	if n := count(pub, "muehle/hf/pa/state"); n != 1 {
		t.Fatalf("idle duplicates published: %d", n)
	}
	tx := idle
	tx.PTT, tx.FwdW = true, 500
	b.HandleStatus(tx)
	b.HandleStatus(tx)
	if n := count(pub, "muehle/hf/pa/state"); n != 3 {
		t.Fatalf("tx snapshots published %d, want every one (3 total)", n)
	}
	s := lastJSON(t, pub, "muehle/hf/pa/state")
	if s["keyed"] != "tx" || s["fwd_power_w"] != float64(500) || s["device_online"] != true || s["ts"] == "" {
		t.Fatalf("state = %v", s)
	}
}

func TestSetDeviceOffline(t *testing.T) {
	b, pub := newTestBridge(false, nil)
	b.HandleStatus(om.Status{Known: true, PowerOn: true, Operate: true, PTT: true, FwdW: 800})
	b.SetDeviceOnline(false, "dial: refused")
	s := lastJSON(t, pub, "muehle/hf/pa/state")
	if s["device_online"] != false || s["power"] != "off" || s["keyed"] != "inhibited" || s["fwd_power_w"] != float64(0) || s["error"] != "dial: refused" {
		t.Fatalf("offline state = %v", s)
	}
}

func TestHandleCommand(t *testing.T) {
	cmd := &fakeCmd{}
	b, _ := newTestBridge(true, cmd)
	b.HandleCommand([]byte(`{"action":"set_mode","value":"operate"}`))
	b.HandleCommand([]byte(`{"action":"set_band","value":"20m"}`)) // ignored: CAT
	b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`))
	b.HandleCommand([]byte(`not json`))
	if len(cmd.powers) != 1 || cmd.powers[0] != "on" {
		t.Fatalf("SetPower calls = %v", cmd.powers)
	}
	if len(cmd.modes) != 1 || cmd.modes[0] != "operate" {
		t.Fatalf("SetMode calls = %v", cmd.modes)
	}
	cmd.err = errors.New("refused")
	b.HandleCommand([]byte(`{"action":"set_mode","value":"standby"}`)) // logged, no panic
	nb, _ := newTestBridge(false, nil)
	nb.HandleCommand([]byte(`{"action":"set_mode","value":"operate"}`)) // nil commander
}

func TestWarmupCountdownPublished(t *testing.T) {
	b, pub := newTestBridge(false, nil)
	for _, left := range []int{180, 179, 179} {
		b.HandleStatus(om.Status{Known: true, PowerOn: true, WarmupS: left})
	}
	if n := count(pub, "muehle/hf/pa/state"); n != 2 {
		t.Fatalf("published %d states, want one per countdown step (2)", n)
	}
	if s := lastJSON(t, pub, "muehle/hf/pa/state"); s["warmup_s"] != float64(179) || s["pa_state"] != "WARMUP" {
		t.Fatalf("state = %v", s)
	}
	b.HandleStatus(om.Status{Known: true, PowerOn: true})
	if s := lastJSON(t, pub, "muehle/hf/pa/state"); s["warmup_s"] != nil || s["pa_state"] != "STANDBY" {
		t.Fatalf("state after warm-up = %v", s)
	}
}
