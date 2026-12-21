package bridge

import (
	"codeberg.org/kgbvax/stationa/shared/mqtt/memopub"
	"encoding/json"
	"testing"
)

// fakeCommander records /cmd dispatches without touching a Shelly.
type fakeCommander struct {
	calls []bool
	err   error
}

func (f *fakeCommander) SetPower(on bool) error {
	f.calls = append(f.calls, on)
	return f.err
}

type testLogger struct{ t *testing.T }

func (l *testLogger) Infof(f string, a ...any) { l.t.Logf("INFO: "+f, a...) }
func (l *testLogger) Warnf(f string, a ...any) { l.t.Logf("WARN: "+f, a...) }
func (l *testLogger) Debugf(string, ...any)    {}

func newTestBridge(t *testing.T, cmd Commander) (*SlotBridge, *memopub.Recorder) {
	t.Helper()
	pub := memopub.New()
	cfg := Config{
		Site:         "muehle",
		Station:      "power",
		Slot:         "master",
		Location:     "bauwagen",
		Host:         "shari",
		AvailTopic:   "muehle/power/master/status",
		DeviceModel:  "Shelly Plus 1PM",
		DeviceSerial: "shellyplus1pm-aa",
		FailSafe:     "off",
		Commander:    cmd,
	}
	b := New(cfg, pub, &testLogger{t})
	b.SetConnected(true) // tests assume the slot client is up
	return b, pub
}

func lastMsg(msgs []memopub.Msg, topic string) (memopub.Msg, bool) {
	var found memopub.Msg
	ok := false
	for _, m := range msgs {
		if m.Topic == topic {
			found = m
			ok = true
		}
	}
	return found, ok
}

func TestPublishMeta(t *testing.T) {
	b, pub := newTestBridge(t, &fakeCommander{})
	b.PublishMeta()
	msg, ok := lastMsg(pub.Messages(), "muehle/power/master/meta")
	if !ok {
		t.Fatal("no /meta published")
	}
	if !msg.Retained {
		t.Error("/meta must be retained")
	}
	var m map[string]any
	if err := json.Unmarshal(msg.Payload, &m); err != nil {
		t.Fatalf("unmarshal meta: %v", err)
	}
	if m["role"] != "power" {
		t.Errorf("role = %v, want power", m["role"])
	}
	if m["link"] != "wifi" {
		t.Errorf("link = %v, want wifi", m["link"])
	}
	caps, _ := m["capabilities"].(map[string]any)
	if caps == nil || caps["fail_safe"] != "off" {
		t.Errorf("capabilities.fail_safe = %v, want off", caps)
	}
	expose, _ := m["expose"].(map[string]any)
	fields, _ := expose["fields"].([]any)
	f0, _ := fields[0].(map[string]any)
	if f0["key"] != "power" || f0["writable"] != true {
		t.Errorf("power field = %v, want writable power", f0)
	}
	cmd, _ := f0["command"].(map[string]any)
	if cmd["action"] != "set_power" || cmd["value_key"] != "value" {
		t.Errorf("power command = %v, want set_power/value", cmd)
	}
}

func TestHandleTelemetryStateSnapshot(t *testing.T) {
	b, pub := newTestBridge(t, &fakeCommander{})
	b.HandleTelemetry("on", nil)
	msg, ok := lastMsg(pub.Messages(), "muehle/power/master/state")
	if !ok {
		t.Fatal("no /state published")
	}
	if !msg.Retained {
		t.Error("/state must be retained")
	}
	var snap struct {
		TS           string `json:"ts"`
		Power        string `json:"power"`
		DeviceOnline bool   `json:"device_online"`
	}
	if err := json.Unmarshal(msg.Payload, &snap); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if snap.Power != "on" || !snap.DeviceOnline {
		t.Errorf("state = %+v, want power=on device_online=true", snap)
	}
}

func TestHandleTelemetryDedup(t *testing.T) {
	b, pub := newTestBridge(t, &fakeCommander{})
	b.HandleTelemetry("on", nil)
	b.HandleTelemetry("on", nil) // unchanged → must not re-publish
	stateCount := 0
	for _, m := range pub.Messages() {
		if m.Topic == "muehle/power/master/state" {
			stateCount++
		}
	}
	if stateCount != 1 {
		t.Errorf("published /state %d times for unchanged telemetry, want 1", stateCount)
	}
}

// "<id>/online" = "true" proves the link only: a plug that is off must stay
// off, and recovering from an outage must keep the last relay reading.
func TestMarkDeviceOnlineKeepsPower(t *testing.T) {
	b, pub := newTestBridge(t, &fakeCommander{})
	b.HandleTelemetry("off", nil)
	b.MarkDeviceOffline("shelly online=false")
	b.MarkDeviceOnline()
	msg, ok := lastMsg(pub.Messages(), "muehle/power/master/state")
	if !ok {
		t.Fatal("no /state published")
	}
	var snap struct {
		Power        string `json:"power"`
		DeviceOnline bool   `json:"device_online"`
		Error        string `json:"error"`
	}
	if err := json.Unmarshal(msg.Payload, &snap); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if snap.Power != "off" || !snap.DeviceOnline || snap.Error != "" {
		t.Errorf("state = %+v, want power=off device_online=true no error", snap)
	}
}

func TestHandleCommandSetPower(t *testing.T) {
	cmd := &fakeCommander{}
	b, _ := newTestBridge(t, cmd)
	b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`))
	b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`))
	if len(cmd.calls) != 2 || !cmd.calls[0] || cmd.calls[1] {
		t.Errorf("SetPower calls = %v, want [true false]", cmd.calls)
	}
}

func TestReassertIntent(t *testing.T) {
	cmd := &fakeCommander{}
	b, _ := newTestBridge(t, cmd)
	b.ReassertIntent() // no /cmd yet: nothing to re-apply
	if len(cmd.calls) != 0 {
		t.Fatalf("SetPower calls before any /cmd = %v, want none", cmd.calls)
	}
	b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`))
	b.HandleCommand([]byte(`{"action":"set_power","value":"sleep"}`)) // rejected: must not change the intent
	b.ReassertIntent()
	if len(cmd.calls) != 2 || cmd.calls[0] || cmd.calls[1] {
		t.Errorf("SetPower calls = %v, want [false false]", cmd.calls)
	}
}

func TestHandleCommandRejectsUnknown(t *testing.T) {
	cmd := &fakeCommander{}
	b, _ := newTestBridge(t, cmd)
	b.HandleCommand([]byte(`{"action":"frobnicate","value":"x"}`))
	b.HandleCommand([]byte(`{"action":"set_power","value":"sleep"}`))
	if len(cmd.calls) != 0 {
		t.Errorf("unexpected SetPower calls = %v", cmd.calls)
	}
}

func TestDisconnectedDoesNotPublishState(t *testing.T) {
	b, pub := newTestBridge(t, &fakeCommander{})
	b.SetConnected(false)
	b.HandleTelemetry("on", nil)
	for _, m := range pub.Messages() {
		if m.Topic == "muehle/power/master/state" {
			t.Error("must not publish /state while disconnected (LWT covers liveness)")
		}
	}
}

// /state.apower carries the power draw of a Gen2+ plug in whole watts: 0 W
// is published (it is the PC-off reading powerseq waits for), noise below
// 1 W does not republish, and an offline device drops the stale reading.
func TestHandleTelemetryApower(t *testing.T) {
	b, pub := newTestBridge(t, &fakeCommander{})
	w := func(v float64) *float64 { return &v }
	stateCount := func() int {
		n := 0
		for _, m := range pub.Messages() {
			if m.Topic == "muehle/power/master/state" {
				n++
			}
		}
		return n
	}
	apowerOf := func() (float64, bool) {
		msg, ok := lastMsg(pub.Messages(), "muehle/power/master/state")
		if !ok {
			t.Fatal("no /state published")
		}
		var snap map[string]any
		if err := json.Unmarshal(msg.Payload, &snap); err != nil {
			t.Fatal(err)
		}
		v, ok := snap["apower"].(float64)
		return v, ok
	}

	b.HandleTelemetry("on", nil)
	if _, ok := apowerOf(); ok {
		t.Error("apower published without a reading")
	}
	b.HandleTelemetry("on", w(84.6))
	if v, ok := apowerOf(); !ok || v != 85 {
		t.Errorf("apower = %v (%v), want 85", v, ok)
	}
	n := stateCount()
	b.HandleTelemetry("on", w(85.2)) // rounds to the same watt
	if stateCount() != n {
		t.Error("sub-watt change republished /state")
	}
	b.HandleTelemetry("on", nil) // an announce without apower keeps the reading
	if v, ok := apowerOf(); !ok || v != 85 {
		t.Errorf("apower after an announce without it = %v (%v), want 85", v, ok)
	}
	b.HandleTelemetry("off", w(0))
	if v, ok := apowerOf(); !ok || v != 0 {
		t.Errorf("apower = %v (%v), want a published 0", v, ok)
	}
	b.MarkDeviceOffline("shelly online=false")
	if _, ok := apowerOf(); ok {
		t.Error("offline /state still carries apower")
	}
}
