package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"codeberg.org/kgbvax/stationa/shared/mqtt/memopub"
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
	b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false)
	b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false)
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
	b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false)
	b.HandleCommand([]byte(`{"action":"set_power","value":"sleep"}`), false) // rejected: must not change the intent
	b.ReassertIntent()
	if len(cmd.calls) != 2 || cmd.calls[0] || cmd.calls[1] {
		t.Errorf("SetPower calls = %v, want [false false]", cmd.calls)
	}
}

func TestHandleCommandRejectsUnknown(t *testing.T) {
	cmd := &fakeCommander{}
	b, _ := newTestBridge(t, cmd)
	b.HandleCommand([]byte(`{"action":"frobnicate","value":"x"}`), false)
	b.HandleCommand([]byte(`{"action":"set_power","value":"sleep"}`), false)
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

// fakeClock is a settable clock for the adoption windows.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }

// flakyPub fails every publish while fail is set, else records it.
type flakyPub struct {
	*memopub.Recorder
	fail bool
}

func (f *flakyPub) Publish(topic string, retained bool, payload []byte) error {
	if f.fail {
		return errors.New("publish timed out")
	}
	return f.Recorder.Publish(topic, retained, payload)
}

// warnLogger counts warnings.
type warnLogger struct {
	testLogger
	warns []string
}

func (l *warnLogger) Warnf(f string, a ...any) {
	l.warns = append(l.warns, fmt.Sprintf(f, a...))
	l.testLogger.Warnf(f, a...)
}

type adoptRig struct {
	b   *SlotBridge
	pub *flakyPub
	cmd *fakeCommander
	clk *fakeClock
	log *warnLogger
}

// newAdoptRig returns a bridge in its live steady state: connected long ago,
// the Shelly online, intent off and the relay off.
func newAdoptRig(t *testing.T) *adoptRig {
	t.Helper()
	r := &adoptRig{
		pub: &flakyPub{Recorder: memopub.New()},
		cmd: &fakeCommander{},
		clk: &fakeClock{t: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)},
		log: &warnLogger{testLogger: testLogger{t}},
	}
	r.b = New(Config{Site: "muehle", Station: "power", Slot: "master", Commander: r.cmd}, r.pub, r.log)
	r.b.now = r.clk.now
	r.b.SetConnected(true)
	r.b.MarkDeviceOnline() // the retained online=true on connect
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false)
	r.b.HandleTelemetry("off", nil)
	r.clk.add(time.Hour)
	return r
}

// tick advances the clock and runs Tick, as the 2 s ticker does.
func (r *adoptRig) tick(d time.Duration) { r.clk.add(d); r.b.Tick() }

func (r *adoptRig) cmdRewrites() []string {
	var out []string
	for _, m := range r.pub.Messages() {
		if m.Topic == "muehle/power/master/cmd" {
			if !m.Retained {
				out = append(out, "NOT-RETAINED")
				continue
			}
			var c struct{ Value string }
			_ = json.Unmarshal(m.Payload, &c)
			out = append(out, c.Value)
		}
	}
	return out
}

// echo delivers the bridge's own rewrites back to it, as the /cmd subscription does.
func (r *adoptRig) echo(seen *int) {
	for _, v := range r.cmdRewrites()[*seen:] {
		r.b.HandleCommand([]byte(`{"action":"set_power","value":"`+v+`"}`), false)
	}
	*seen = len(r.cmdRewrites())
}

func wantRewrites(t *testing.T, r *adoptRig, want ...string) {
	t.Helper()
	if got := r.cmdRewrites(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("retained /cmd rewrites = %v, want %v", got, want)
	}
}

// The 2027-01-02 incident: intent off, the plug switched on by hand. After
// the confirmation delay the bridge adopts "on" and rewrites the retained
// /cmd, without commanding the relay; a Shelly reconnect then re-applies "on".
func TestOutsideChangeAdoptedAfterConfirm(t *testing.T) {
	r := newAdoptRig(t)
	calls := len(r.cmd.calls)
	r.b.HandleTelemetry("on", nil)
	r.tick(2 * time.Second)
	wantRewrites(t, r) // not yet: inside the confirmation delay
	r.tick(4 * time.Second)
	wantRewrites(t, r, "on")
	if len(r.cmd.calls) != calls {
		t.Errorf("adoption commanded the relay: %v", r.cmd.calls[calls:])
	}
	r.b.ReassertIntent()
	if got := r.cmd.calls[len(r.cmd.calls)-1]; !got {
		t.Error("reassert after adoption sent off, want on")
	}
}

// Review finding 1: the echo of the rewrite must not open the command window
// and hide a second press a few seconds later.
func TestEchoDoesNotHideSecondPress(t *testing.T) {
	r := newAdoptRig(t)
	seen := 0
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	r.echo(&seen)
	wantRewrites(t, r, "on")
	r.clk.add(3 * time.Second)
	r.b.HandleTelemetry("off", nil) // second press, 3 s after the echo
	r.tick(6 * time.Second)
	wantRewrites(t, r, "on", "off")
}

// Review finding 2: a rebooted Shelly announces its power-on default before
// its live online=true. The reconnect must cancel the pending change, and the
// intent must stay for the self-heal.
func TestRebootStatusBeforeOnlineNotAdopted(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false)
	r.b.HandleTelemetry("on", nil)
	r.clk.add(time.Hour)
	r.b.HandleTelemetry("off", nil) // power-on default, announced first
	r.clk.add(time.Second)
	r.b.MarkDeviceOnline()
	r.b.ReassertIntent() // the live online=true
	if got := r.cmd.calls[len(r.cmd.calls)-1]; !got {
		t.Fatal("reassert sent off, want on (self-heal lost)")
	}
	r.tick(10 * time.Second)
	wantRewrites(t, r)
	// Inside the reconnect window a later default announce is ignored as well.
	r.b.HandleTelemetry("on", nil)
	r.clk.add(15 * time.Second)
	r.b.HandleTelemetry("off", nil)
	r.tick(10 * time.Second)
	wantRewrites(t, r)
}

// The status after an outage is not an outside change, even when it differs
// from the intent (it is the state the Shelly came back with).
func TestChangeAfterOutageNotAdopted(t *testing.T) {
	r := newAdoptRig(t)
	r.b.MarkDeviceOffline("shelly online=false")
	r.b.HandleTelemetry("on", nil) // differs from intent off
	r.tick(10 * time.Second)
	wantRewrites(t, r)
}

// The first reading after a start is not a change from a known position. This
// is the real start-up order: the retained online=true first, then a status.
func TestFirstReadingAfterStartNotAdopted(t *testing.T) {
	r := &adoptRig{pub: &flakyPub{Recorder: memopub.New()}, cmd: &fakeCommander{},
		clk: &fakeClock{t: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)}, log: &warnLogger{testLogger: testLogger{t}}}
	r.b = New(Config{Site: "muehle", Station: "power", Slot: "master", Commander: r.cmd}, r.pub, r.log)
	r.b.now = r.clk.now
	r.clk.add(time.Hour)
	r.b.SetConnected(true)
	r.clk.add(time.Hour) // past the connect window, to test the first-reading guard alone
	r.b.MarkDeviceOnline()
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false)
	r.clk.add(time.Hour)
	r.b.HandleTelemetry("on", nil)
	r.tick(10 * time.Second)
	wantRewrites(t, r)
}

// Review finding 3: right after the bridge's own MQTT connect, queued
// announces and the retained /cmd replay arrive in either order.
func TestChangeRightAfterBridgeConnectNotAdopted(t *testing.T) {
	r := newAdoptRig(t)
	r.b.SetConnected(false)
	r.b.SetConnected(true)
	r.clk.add(5 * time.Second)
	r.b.HandleTelemetry("on", nil)
	r.tick(10 * time.Second)
	wantRewrites(t, r)
}

// While the slot client is down nothing is adopted (the rewrite could not be
// published, and the replay on reconnect would race it).
func TestChangeWhileBridgeDisconnectedNotAdopted(t *testing.T) {
	r := newAdoptRig(t)
	r.b.SetConnected(false)
	r.b.HandleTelemetry("on", nil)
	r.tick(10 * time.Second)
	r.b.SetConnected(true) // an intent adopted while down would be published now
	r.tick(2 * time.Second)
	wantRewrites(t, r)
}

// Announces right after the bridge's own command are not outside changes.
func TestOwnCommandNotAdopted(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false)
	r.clk.add(time.Second)
	r.b.HandleTelemetry("on", nil) // the first command's announce, out of step with the intent
	r.tick(6 * time.Second)        // the second announce is still on its way
	r.b.HandleTelemetry("off", nil)
	r.tick(2 * time.Second)
	wantRewrites(t, r)
}

// A press that is undone before the confirmation is not adopted.
func TestChangeBackCancelsPending(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleTelemetry("on", nil)
	r.clk.add(2 * time.Second)
	r.b.HandleTelemetry("off", nil)
	r.clk.add(2 * time.Second)
	r.b.HandleTelemetry("on", nil) // a new change: its own full delay starts now
	r.tick(2 * time.Second)
	wantRewrites(t, r)
	r.tick(4 * time.Second)
	wantRewrites(t, r, "on")
}

// An online announce from the Shelly cancels a pending change (it may be the
// Shelly reconnecting after a reboot).
func TestOnlineAnnounceCancelsPending(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleTelemetry("on", nil)
	r.clk.add(time.Second)
	r.b.MarkDeviceOnline()
	r.tick(10 * time.Second)
	wantRewrites(t, r)
}

// A change that matches the intent needs no rewrite.
func TestChangeMatchingIntentNotRewritten(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false)
	r.clk.add(time.Hour) // the relay did not follow at once
	r.b.HandleTelemetry("on", nil)
	r.tick(10 * time.Second)
	wantRewrites(t, r)
}

// Review finding 4: a failed rewrite is retried on the next tick.
func TestFailedRewriteRetried(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	wantRewrites(t, r)
	r.pub.fail = false
	r.tick(2 * time.Second)
	wantRewrites(t, r) // backoff: a stalled broker must not block every tick
	r.tick(rewriteRetryAfter)
	wantRewrites(t, r, "on")
	r.tick(2 * time.Second)
	wantRewrites(t, r, "on") // published once, not on every tick
}

// Re-review finding 4: a rewrite still outstanding when the bridge reconnects.
// The broker replays the old retained "off" before the next tick: it must not
// switch the plug off against the operator, and the rewrite still goes out.
func TestReplayDuringOutstandingRewriteKeepsRelay(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil) // operator presses the button
	r.tick(6 * time.Second)        // adopted, publish fails
	wantRewrites(t, r)
	r.pub.fail = false
	r.b.SetConnected(false)
	r.clk.add(5 * time.Second)
	r.b.SetConnected(true)
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), true) // the stale replay
	if len(r.cmd.calls) != sets {
		t.Fatalf("stale replay switched the plug: %v", r.cmd.calls[sets:])
	}
	r.tick(2 * time.Second) // the replay resets the backoff: publish at once
	wantRewrites(t, r, "on")
}

// A live command wins over an outstanding rewrite, even if it differs.
func TestLiveCommandWinsOverOutstandingRewrite(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	r.pub.fail = false
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false)
	if got := r.cmd.calls[sets:]; fmt.Sprint(got) != "[false]" {
		t.Fatalf("live command calls = %v, want [false]", got)
	}
	r.tick(rewriteRetryAfter)
	wantRewrites(t, r) // the rewrite was dropped
}

// A replay that matches the outstanding rewrite is applied normally and ends it.
func TestReplayMatchingOutstandingRewrite(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	r.pub.fail = false
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), true)
	r.tick(rewriteRetryAfter)
	wantRewrites(t, r)
}

// Review finding 6: a relay that stays away from the intent (a change inside
// a window) is not adopted, but it is warned about once.
func TestLastingMismatchWarnsOnce(t *testing.T) {
	r := newAdoptRig(t)
	r.b.ReassertIntent() // opens the reconnect window
	r.clk.add(time.Second)
	r.b.MarkDeviceOnline()
	r.b.HandleTelemetry("on", nil) // inside the window: not adopted
	base := len(r.log.warns)
	for i := 0; i < 100; i++ {
		r.tick(2 * time.Second)
	}
	wantRewrites(t, r)
	if n := len(r.log.warns) - base; n != 1 {
		t.Fatalf("mismatch warnings = %d, want 1: %v", n, r.log.warns[base:])
	}
}

// Second review, finding A (with a failed publish): the operator presses on,
// the rewrite fails, then presses off before the retry. The retry must not
// publish the stale "on", whose echo would switch the plug back on.
func TestSecondPressBeforeRetryHoldsStaleRewrite(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second) // adopted on, publish fails
	r.pub.fail = false
	r.clk.add(rewriteRetryAfter - 3*time.Second)
	sets := len(r.cmd.calls)
	r.b.HandleTelemetry("off", nil) // second press
	r.tick(3 * time.Second)         // the retry time: rewrite dropped
	wantRewrites(t, r)
	r.tick(3 * time.Second) // the off press is confirmed
	wantRewrites(t, r, "off")
	seen := 0
	r.echo(&seen)
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("SetPower calls = %v, want none", got)
	}
}

// Second review, finding A (no failure): a second press whose status arrives
// between the rewrite publish and its echo. The echo must not undo it.
func TestEchoAfterSecondPressDoesNotUndoIt(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	wantRewrites(t, r, "on")
	sets := len(r.cmd.calls)
	r.clk.add(time.Second)
	r.b.HandleTelemetry("off", nil) // second press before the echo
	seen := 0
	r.echo(&seen) // the echo "on"
	r.tick(6 * time.Second)
	wantRewrites(t, r, "on", "off")
	r.echo(&seen)
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("SetPower calls = %v, want none", got)
	}
}

// Second review, finding B: the rewrite is published, but the broker replays
// the old retained value to the new /cmd subscription before it stores it.
func TestReplayAfterPublishedRewriteKeepsRelay(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	r.pub.fail = false
	r.b.SetConnected(false)
	r.clk.add(time.Minute)
	r.b.SetConnected(true)
	r.tick(2 * time.Second) // the OnConnect tick publishes the rewrite
	wantRewrites(t, r, "on")
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), true) // stale replay
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("stale replay switched the plug: %v", got)
	}
	seen := 0
	r.echo(&seen)
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("echo switched the plug: %v", got)
	}
}

// An echo that never arrives stops the replay guard after the reconnect window.
func TestLostEchoExpires(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	wantRewrites(t, r, "on")
	r.tick(adoptAfterReconnect) // echo lost
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), true)
	if got := r.cmd.calls[sets:]; fmt.Sprint(got) != "[false]" {
		t.Fatalf("calls = %v, want [false]", got)
	}
}

// Second review, finding C: a job that ran while the client was disconnected
// left b.state apart from b.last. The next equal announce must correct it, so
// the following press is adopted.
func TestStateCorrectedAfterDisconnectedJob(t *testing.T) {
	r := newAdoptRig(t)
	r.b.SetConnected(false)
	r.b.MarkDeviceOffline("queued before the drop")
	r.clk.add(time.Minute)
	r.b.SetConnected(true)
	r.b.MarkDeviceOnline()
	r.b.HandleTelemetry("off", nil) // equal to the last published snapshot
	r.clk.add(time.Minute)          // past the connect window
	r.b.HandleTelemetry("on", nil)  // press
	r.tick(6 * time.Second)
	wantRewrites(t, r, "on")
}

// Third review: the Shelly reboots while an adopted rewrite waits for its
// retry. Its power-on default (off) must not drop the rewrite: once
// ReassertIntent brings the relay back on, the rewrite goes out, so a later
// replay cannot cut the plug.
func TestRebootDuringRetryKeepsRewrite(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second) // adopted on, publish fails
	r.pub.fail = false
	r.clk.add(5 * time.Second)
	r.b.MarkDeviceOffline("shelly online=false")
	r.b.HandleTelemetry("off", nil) // first status after the reboot: power-on default
	r.tick(2 * time.Second)
	r.b.MarkDeviceOnline()
	r.b.ReassertIntent()
	if got := r.cmd.calls[len(r.cmd.calls)-1]; !got {
		t.Fatalf("ReassertIntent sent off, want on")
	}
	r.b.HandleTelemetry("on", nil)
	for i := 0; i < 20; i++ {
		r.tick(2 * time.Second)
	}
	wantRewrites(t, r, "on")
}

// Third review: press on (rewrite fails), press off, and back on within the
// confirmation delay. The change back cancels the pending off; the kept
// rewrite "on" must still go out.
func TestPressBackDuringRetryKeepsRewrite(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	r.pub.fail = false
	r.clk.add(time.Second)
	r.b.HandleTelemetry("off", nil)
	r.tick(2 * time.Second)
	r.b.HandleTelemetry("on", nil) // back within 5 s
	for i := 0; i < 20; i++ {
		r.tick(2 * time.Second)
	}
	wantRewrites(t, r, "on")
}

// Third review: a relay that stays away from an outstanding rewrite is warned
// about once.
func TestRelayStuckAwayFromRewriteWarns(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	r.pub.fail = false
	r.b.ReassertIntent() // cancels any pending change, opens the reconnect window
	r.b.HandleTelemetry("off", nil)
	base := len(r.log.warns)
	for i := 0; i < 100; i++ {
		r.tick(2 * time.Second)
	}
	wantRewrites(t, r)
	if n := len(r.log.warns) - base; n != 1 {
		t.Fatalf("warnings = %d, want 1: %v", n, r.log.warns[base:])
	}
}

// Third review side note: a differing retained replay while a published
// rewrite waits for its echo re-arms the rewrite, so the broker ends with the
// adopted value.
func TestReplayDuringEchoWaitRepublishes(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	wantRewrites(t, r, "on")
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), true)
	r.tick(2 * time.Second)
	wantRewrites(t, r, "on", "on")
	sets := len(r.cmd.calls)
	seen := 0
	r.echo(&seen)                   // both echoes
	r.b.HandleTelemetry("off", nil) // a press after the echoes is still adopted
	r.tick(6 * time.Second)
	wantRewrites(t, r, "on", "on", "off")
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("echoes switched the plug: %v", got)
	}
}

// Third review, medium: a timed-out rewrite that paho delivers late (after a
// reconnect) must not undo a newer press, and the broker must end with the
// newer value.
func TestLateCopyOfTimedOutRewriteAfterSecondPress(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second) // adopted on, publish times out
	r.b.HandleTelemetry("off", nil)
	r.tick(2 * time.Second)
	r.tick(4 * time.Second) // off adopted, its publish waits for the retry
	r.pub.fail = false
	sets := len(r.cmd.calls)
	r.b.SetConnected(false)
	r.b.SetConnected(true)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false) // the late copy
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("late copy switched the plug: %v", got)
	}
	r.tick(2 * time.Second)
	wantRewrites(t, r, "off")
}

// A late copy that arrives after a live command republishes that command's
// value, because the late copy overwrote the broker's retained value.
func TestLateCopyAfterLiveCommandRepublishesIntent(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second) // adopted on, publish times out
	r.pub.fail = false
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false) // hf_console
	r.b.HandleTelemetry("off", nil)
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false) // the late copy
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("late copy switched the plug: %v", got)
	}
	r.tick(2 * time.Second)
	wantRewrites(t, r, "off")
}

// Third review, low: a live non-retained command with the value of a pending
// press must not cancel the /cmd rewrite: the broker does not retain it.
func TestLiveSameValueCommandKeepsRewrite(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleTelemetry("on", nil)
	r.tick(2 * time.Second)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false) // testui, non-retained
	r.tick(2 * time.Second)
	wantRewrites(t, r, "on")
}

// The bridge keeps waiting for late copies while a rewrite is outstanding and
// right after its own reconnect, even if the first attempt is long ago.
func TestLateCopyAfterLongFailure(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second) // attempt "on" times out
	r.b.HandleTelemetry("off", nil)
	for i := 0; i < 60; i++ { // 2 minutes of failing retries of "off"
		r.tick(2 * time.Second)
	}
	r.b.SetConnected(false)
	r.clk.add(time.Minute)
	r.b.SetConnected(true)
	r.pub.fail = false
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false) // paho resends the old attempt
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("late copy switched the plug: %v", got)
	}
}

// Fourth review, medium: a timed-out rewrite that the broker stores and echoes
// after a stall, with no reconnect, must not switch the relay against a newer
// live command.
func TestLateCopyWithoutReconnect(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second) // adopted on, publish times out
	r.pub.fail = false
	r.clk.add(10 * time.Second)                                              // the PUBACK wait
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false) // hf_console
	r.b.HandleTelemetry("off", nil)
	r.tick(2 * time.Second)
	r.clk.add(30 * time.Second) // the stall ends
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false) // the late copy
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("late copy switched the plug: %v", got)
	}
	r.tick(2 * time.Second)
	wantRewrites(t, r, "off")
}

// Tracking of a timed-out publish ends after lateCopyWait, so a later live
// command with that value is applied.
func TestTimedOutTrackingExpires(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	r.pub.fail = false
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false)
	r.b.HandleTelemetry("off", nil)
	for i := 0; i < 65; i++ { // 130 s: more than 2 minutes after the failure
		r.tick(2 * time.Second)
	}
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false)
	if got := r.cmd.calls[sets:]; fmt.Sprint(got) != "[true]" {
		t.Fatalf("calls = %v, want [true]", got)
	}
}

// Fourth review, low: after a newer live command, the replay of that command
// on a reconnect must not re-arm a rewrite of the older published value.
func TestReplayOfNewerLiveCommandDoesNotRearmOldRewrite(t *testing.T) {
	r := newAdoptRig(t)
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second)
	seen := 0
	r.echo(&seen) // lastPub = on
	r.clk.add(3 * time.Second)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false) // hf_console
	r.b.HandleTelemetry("off", nil)
	r.clk.add(2 * time.Second)
	r.b.SetConnected(false)
	r.b.SetConnected(true)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), true) // its replay
	r.clk.add(10 * time.Minute)
	r.b.MarkDeviceOffline("reboot")
	r.b.HandleTelemetry("on", nil) // power-on default before online=true
	r.tick(2 * time.Second)
	wantRewrites(t, r, "on") // only the first adoption
}

// Fifth review, low: a retained replay of the published value must not use up
// the count of a timed-out attempt that paho still holds. When that attempt
// reaches the broker after a newer live command, the bridge must publish the
// intent again and not apply the stale copy.
func TestReplayDoesNotConsumeEchoCount(t *testing.T) {
	r := newAdoptRig(t)
	r.pub.fail = true
	r.b.HandleTelemetry("on", nil)
	r.tick(6 * time.Second) // attempt 1 "on" times out
	r.clk.add(40 * time.Second)
	r.b.SetConnected(false)
	r.b.SetConnected(true)
	r.tick(2 * time.Second) // attempt 2 "on" times out too
	r.pub.fail = false
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false)  // paho resends attempt 1
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), true)   // the subscribe replay
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"off"}`), false) // hf_console
	r.b.HandleTelemetry("off", nil)
	sets := len(r.cmd.calls)
	r.b.HandleCommand([]byte(`{"action":"set_power","value":"on"}`), false) // attempt 2 arrives late
	if got := r.cmd.calls[sets:]; len(got) != 0 {
		t.Fatalf("late copy switched the plug: %v", got)
	}
	r.tick(2 * time.Second)
	wantRewrites(t, r, "off")
}
