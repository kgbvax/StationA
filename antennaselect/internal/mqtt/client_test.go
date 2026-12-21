package mqtt

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"

	"antennaselect/internal/config"
	"antennaselect/internal/reconcile"
)

// okToken is a non-blocking token: Wait() returns immediately (the recording fake's
// Publish never touches a broker). Used by the PA band-follow publish test.
type okToken struct{}

func (okToken) Wait() bool                     { return true }
func (okToken) WaitTimeout(time.Duration) bool { return true }
func (okToken) Done() <-chan struct{}          { return make(chan struct{}) }
func (okToken) Error() error                   { return nil }

// recordedMsg captures one Publish call.
type recordedMsg struct {
	topic    string
	qos      byte
	retained bool
	payload  []byte
}

// fakePaho embeds a nil paho.Client so only Publish is exercised; the test never calls any
// other paho method (no Connect/Subscribe/IsConnectionOpen on this path).
type fakePaho struct {
	paho.Client
	pub func(topic string, qos byte, retained bool, payload any) paho.Token
}

func (f fakePaho) Publish(topic string, qos byte, retained bool, payload any) paho.Token {
	return f.pub(topic, qos, retained, payload)
}

// blockingToken blocks Wait() until `release` is closed. It stands in for a slow broker:
// its Wait() blocks indefinitely until released, the exact condition that deadlocked paho's
// inline dispatch before the worker fix (update publishes synchronously; an inline
// onRadioState would block paho's matchAndDispatch goroutine waiting for the PUBACK the
// stalled read loop can never deliver).
type blockingToken struct{ release <-chan struct{} }

func (t blockingToken) Wait() bool { <-t.release; return true }
func (t blockingToken) WaitTimeout(d time.Duration) bool {
	select {
	case <-t.release:
		return true
	case <-time.After(d):
		return false
	}
}
func (t blockingToken) Done() <-chan struct{} { return make(chan struct{}) }
func (t blockingToken) Error() error          { return nil }

// fakeMessage is a minimal paho.Message for handler tests that never touch a real client.
type fakeMessage struct {
	topic   string
	payload []byte
}

func (m fakeMessage) Duplicate() bool   { return false }
func (m fakeMessage) Qos() byte         { return 0 }
func (m fakeMessage) Retained() bool    { return false }
func (m fakeMessage) Topic() string     { return m.topic }
func (m fakeMessage) MessageID() uint16 { return 0 }
func (m fakeMessage) Payload() []byte   { return m.payload }
func (m fakeMessage) Ack()              {}

// TestOnRadioStateDefersReconcile is the regression guard for the paho-handler deadlock.
// onRadioState runs on paho's matchAndDispatch goroutine (OrderMatters is the default) and
// must NOT run update() inline, because update() publishes synchronously and that blocks
// dispatch after the first message. Against the pre-fix code (`c.update(...)` called
// directly inside onRadioState) this test hangs at the first select and fails on timeout;
// with the worker it returns immediately and the deferred reconcile/publish later runs
// (and blocks) on the worker goroutine, not paho's.
func TestOnRadioStateDefersReconcile(t *testing.T) {
	release := make(chan struct{})
	reached := make(chan struct{})
	var once sync.Once
	var calls int32
	fake := fakePaho{pub: func(string, byte, bool, any) paho.Token {
		atomic.AddInt32(&calls, 1)
		once.Do(func() { close(reached) })
		return blockingToken{release: release}
	}}

	// Minimal reconciler: update() reaches publishJSON on the first call regardless of the
	// decision (haveDecision is false), so the publish — and thus the block — is hit.
	rec := reconcile.New(config.Config{})
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		client: fake,
		rec:    rec,
		site:   "s", station: "st", slot: "sl",
		jobs:   make(chan func(), 256),
		ctx:    ctx,
		cancel: cancel,
	}
	// The worker is started only after the Phase-1 calls==0 check below, so that
	// assertion is deterministic — no goroutine is draining the queue while
	// onRadioState runs. Starting the worker here would race the check: the worker
	// could reach the (blocking) publish and increment `calls` before the assertion,
	// producing a false "work ran inline" failure. The deadlock teeth come from the
	// Phase-1 timeout, which fires against inline code whether or not a worker exists.

	msg := fakeMessage{
		topic:   "s/st/radio/state",
		payload: []byte(`{"band":"20m","freq_hz":14000000,"tx":"rx"}`),
	}

	// Phase 1 — onRadioState must return without waiting for the (blocked) publish.
	returned := make(chan struct{})
	go func() {
		c.onRadioState(nil, msg)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("onRadioState blocked: reconcile/publish ran inline on the caller (paho-dispatch) goroutine")
	}
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("publish happened during onRadioState (%d call(s)); work ran inline, not deferred", got)
	}

	// Phase 2 — the worker runs the deferred update and reaches the blocking publish.
	go sharedmqtt.RunJobs(ctx, c.jobs)
	select {
	case <-reached:
	case <-time.After(time.Second):
		t.Fatal("worker never reached the deferred publish")
	}
	close(release) // let the publish complete
	cancel()       // tell the worker to exit (cancels its ctx)
}

// TestPABandFollowPublishesSetBandNotRetained drives update() with a SetBand-producing
// input and asserts the PA /cmd emit is QoS 1 and NOT retained (the pa-mqtt-api contract),
// dedups an unchanged band, and advances on a band change — in contrast to the ant-switch
// select emit, which IS retained.
func TestPABandFollowPublishesSetBandNotRetained(t *testing.T) {
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"40m"}},
			Fallback: "fan-dipole",
		},
		BandFollow: config.BandFollow{Resource: "ultrabeam", Slot: "ant-ctrl"},
		PAFollow:   config.PAFollow{Enabled: true, Slot: "pa"},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		// publishJSON marshals to []byte before calling Publish, so payload is already
		// the on-the-wire bytes — record it as-is (re-marshalling []byte base64-encodes it).
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	c := &Client{
		client: fake,
		cfg:    cfg,
		rec:    reconcile.New(cfg),
		site:   "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256),
	}

	paCmds := func() []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		var out []recordedMsg
		for _, m := range record {
			if m.topic == "muehle/hf/pa/cmd" {
				out = append(out, m)
			}
		}
		return out
	}

	// First update: radio online on 20m -> set_band 20m published, NOT retained.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "20m"
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
	})
	if got := paCmds(); len(got) != 1 {
		t.Fatalf("after 20m: expected 1 pa/cmd publish, got %d", len(got))
	} else {
		m := got[0]
		if m.retained {
			t.Error("pa/cmd must be NOT retained (pa-mqtt-api contract)")
		}
		if m.qos != 1 {
			t.Errorf("pa/cmd qos = %d, want 1", m.qos)
		}
		var p struct {
			Action string `json:"action"`
			Value  string `json:"value"`
		}
		if err := json.Unmarshal(m.payload, &p); err != nil {
			t.Fatalf("unmarshal pa/cmd: %v", err)
		}
		if p.Action != "set_band" || p.Value != "20m" {
			t.Errorf("pa/cmd payload = %+v, want action=set_band value=20m", p)
		}
	}

	// Same band again: deduped — no new pa/cmd.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "20m"
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
	})
	if got := paCmds(); len(got) != 1 {
		t.Errorf("after repeat 20m: expected still 1 pa/cmd (dedup), got %d", len(got))
	}

	// Band changes to 40m: a new pa/cmd, still not retained.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "40m"
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
	})
	if got := paCmds(); len(got) != 2 {
		t.Fatalf("after 40m: expected 2 pa/cmd publishes, got %d", len(got))
	}
	if got := paCmds()[1]; got.retained {
		t.Error("second pa/cmd must also be NOT retained")
	}

	// Contrast: the ant-switch select emit (and any frequency emit) IS retained. The
	// first update resolved target port4 against an unknown switch selection, so a select
	// was published retained to ant-switch/cmd.
	mu.Lock()
	var antSwitch *recordedMsg
	for i := range record {
		if record[i].topic == "muehle/hf/ant-switch/cmd" {
			antSwitch = &record[i]
			break
		}
	}
	mu.Unlock()
	if antSwitch == nil {
		t.Fatal("expected a retained ant-switch/cmd select (contrast with not-retained pa/cmd)")
	}
	if !antSwitch.retained {
		t.Error("ant-switch/cmd select must be retained — contrast with the not-retained pa/cmd emit")
	}
}

// TestTunerFollowPublishesSetInlineNotRetained drives update() with a SetInline-producing
// input and asserts the tuner /cmd emit is QoS 1, NOT retained (mirrors the PA /cmd contract),
// carries {"action":"set_inline","value":<bool>}, dedups an unchanged value, and advances on
// a change (engage -> bypass).
func TestTunerFollowPublishesSetInlineNotRetained(t *testing.T) {
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"30m", "40m"}},
			Fallback: "fan-dipole",
		},
		BandFollow:  config.BandFollow{Resource: "ultrabeam", Slot: "ant-ctrl"},
		TunerFollow: config.TunerFollow{Enabled: true, Slot: "tuner", Resource: "fan-dipole", ATUBands: []string{"30m"}},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	c := &Client{
		client: fake,
		cfg:    cfg,
		rec:    reconcile.New(cfg),
		site:   "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256),
	}

	tunerCmds := func() []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		var out []recordedMsg
		for _, m := range record {
			if m.topic == "muehle/hf/tuner/cmd" {
				out = append(out, m)
			}
		}
		return out
	}

	// First update: radio online on 30m, fan-dipole (port6) selected -> set_inline true, not retained.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "30m"
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
		in.SwitchSelected = "port6"
	})
	if got := tunerCmds(); len(got) != 1 {
		t.Fatalf("after 30m: expected 1 tuner/cmd publish, got %d", len(got))
	} else {
		m := got[0]
		if m.retained {
			t.Error("tuner/cmd must be NOT retained")
		}
		if m.qos != 1 {
			t.Errorf("tuner/cmd qos = %d, want 1", m.qos)
		}
		var p struct {
			Action string `json:"action"`
			Value  bool   `json:"value"`
		}
		if err := json.Unmarshal(m.payload, &p); err != nil {
			t.Fatalf("unmarshal tuner/cmd: %v", err)
		}
		if p.Action != "set_inline" || !p.Value {
			t.Errorf("tuner/cmd payload = %+v, want action=set_inline value=true", p)
		}
	}

	// Same state again: deduped — no new tuner/cmd.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "30m"
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
		in.SwitchSelected = "port6"
	})
	if got := tunerCmds(); len(got) != 1 {
		t.Errorf("after repeat 30m: expected still 1 tuner/cmd (dedup), got %d", len(got))
	}

	// Switch to 40m (resonant on fan-dipole, not in atu_bands): set_inline false, not retained.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "40m"
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
		in.SwitchSelected = "port6"
	})
	if got := tunerCmds(); len(got) != 2 {
		t.Fatalf("after 40m: expected 2 tuner/cmd publishes, got %d", len(got))
	} else {
		m := got[1]
		if m.retained {
			t.Error("second tuner/cmd must also be NOT retained")
		}
		var p struct {
			Action string `json:"action"`
			Value  bool   `json:"value"`
		}
		if err := json.Unmarshal(m.payload, &p); err != nil {
			t.Fatalf("unmarshal second tuner/cmd: %v", err)
		}
		if p.Action != "set_inline" || p.Value {
			t.Errorf("second tuner/cmd payload = %+v, want action=set_inline value=false", p)
		}
	}
}

// TestTunerFollowDisabledEmitsNothing asserts that with TunerFollow disabled (the default),
// no tuner/cmd is published even on a non-resonant band — the reconciler returns nil SetInline.
func TestTunerFollowDisabledEmitsNothing(t *testing.T) {
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"fan-dipole": {"30m", "40m"}},
			Fallback: "fan-dipole",
		},
		// TunerFollow left at its zero value (disabled).
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	c := &Client{
		client: fake,
		cfg:    cfg,
		rec:    reconcile.New(cfg),
		site:   "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256),
	}
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "30m"
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
		in.SwitchSelected = "port6"
	})
	mu.Lock()
	defer mu.Unlock()
	for _, m := range record {
		if m.topic == "muehle/hf/tuner/cmd" {
			t.Errorf("tuner disabled: did not expect a tuner/cmd publish, got %s", m.payload)
		}
	}
}

// TestNoAntSwitchCmdOnFrequencyChangeWithinSameBand is a regression guard for the
// reported symptom: changing VFO within the same band must not command the 1:6 relay
// switch. The reconciler resolves the target from band only; the switch is already on
// that target; no ant-switch/cmd should be emitted.
func TestNoAntSwitchCmdOnFrequencyChangeWithinSameBand(t *testing.T) {
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"40m"}},
			Fallback: "fan-dipole",
		},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	c := &Client{
		client: fake, cfg: cfg, rec: reconcile.New(cfg),
		site: "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256),
	}

	// Radio on 20m and switch already reports port4 (ultrabeam).
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "20m"
		in.RadioFreqHz = 14_000_000
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
		in.SwitchSelected = "port4"
	})
	mu.Lock()
	baseline := len(record)
	mu.Unlock()

	// New radio/state: different frequency, still 20m.
	c.update(func(in *reconcile.Inputs) {
		in.RadioFreqHz = 14_200_000
	})

	mu.Lock()
	defer mu.Unlock()
	for _, m := range record[baseline:] {
		if m.topic == "muehle/hf/ant-switch/cmd" {
			t.Errorf("expected no ant-switch/cmd on frequency-only change, got %s", m.payload)
		}
	}
}

// TestReassertionAfterManualOverride verifies that if the switch is manually moved away
// from the reconciler's target, a new radio change re-issues the select. Previously
// lastSelect dedup suppressed this, leaving the station on the wrong antenna.
func TestReassertionAfterManualOverride(t *testing.T) {
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"40m"}},
			Fallback: "fan-dipole",
		},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	c := &Client{
		client: fake, cfg: cfg, rec: reconcile.New(cfg),
		site: "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256),
		now:  func() time.Time { return now },
	}

	antSwitchCmds := func() []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		var out []recordedMsg
		for _, m := range record {
			if m.topic == "muehle/hf/ant-switch/cmd" {
				out = append(out, m)
			}
		}
		return out
	}

	// 1. Startup: target port4, switch reports port1 -> emit select port4.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "20m"
		in.RadioFreqHz = 14_000_000
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
		in.SwitchSelected = "port1"
	})
	if got := antSwitchCmds(); len(got) != 1 {
		t.Fatalf("expected initial select, got %d cmds", len(got))
	}

	// 2. Switch now reports port4 (command took effect).
	c.update(func(in *reconcile.Inputs) {
		in.SwitchSelected = "port4"
	})
	if got := antSwitchCmds(); len(got) != 1 {
		t.Fatalf("expected no new cmd when switch reaches target, got %d", len(got))
	}

	// 3. Manual override: switch moved back to port1 while target is still port4.
	c.update(func(in *reconcile.Inputs) {
		in.SwitchSelected = "port1"
	})
	if got := antSwitchCmds(); len(got) != 2 {
		t.Fatalf("expected reassertion select after manual override, got %d cmds", len(got))
	}

	// 4. A frequency change right after, switch still on port1: the resend is
	// rate-limited (selectResendInterval), so nothing new yet.
	c.update(func(in *reconcile.Inputs) {
		in.RadioFreqHz = 14_200_000
	})
	if got := antSwitchCmds(); len(got) != 2 {
		t.Fatalf("expected no resend within selectResendInterval, got %d cmds", len(got))
	}

	// 5. Once the interval has passed, the next update reasserts.
	now = now.Add(selectResendInterval)
	c.update(func(in *reconcile.Inputs) {
		in.RadioFreqHz = 14_210_000
	})
	if got := antSwitchCmds(); len(got) != 3 {
		t.Fatalf("expected reassertion after selectResendInterval, got %d cmds", len(got))
	}
}

// TestStaleSwitchSelectRateLimited: a switch that is offline with a stale
// retained /state (port4) while the target is off was re-commanded on every
// 5 s idle tick. The first select goes out at once, then at most one per
// selectResendInterval; a new target is still commanded at once.
func TestStaleSwitchSelectRateLimited(t *testing.T) {
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"40m"}},
			Fallback: "fan-dipole",
		},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	c := &Client{
		client: fake, cfg: cfg, rec: reconcile.New(cfg),
		site: "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256),
		now:  func() time.Time { return now },
	}
	selects := func() []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		var out []recordedMsg
		for _, m := range record {
			if m.topic == "muehle/hf/ant-switch/cmd" {
				out = append(out, m)
			}
		}
		return out
	}

	// Station inactive, switch (stale) reports port4: target off, commanded at once.
	c.update(func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = "20m"
		in.RadioFreqHz = 14_000_000
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "inactive"
		in.SwitchSelected = "port4"
	})
	if got := selects(); len(got) != 1 || lastSelect(t, got) != "off" {
		t.Fatalf("want one immediate select off, got %d", len(got))
	}
	// Idle ticks every 5 s for 25 s: no resend.
	for i := 0; i < 5; i++ {
		now = now.Add(idleCheckInterval)
		c.update(func(*reconcile.Inputs) {})
	}
	if got := selects(); len(got) != 1 {
		t.Fatalf("want no resend within selectResendInterval, got %d selects", len(got))
	}
	// At 30 s: one resend, then quiet again.
	now = now.Add(idleCheckInterval)
	c.update(func(*reconcile.Inputs) {})
	now = now.Add(idleCheckInterval)
	c.update(func(*reconcile.Inputs) {})
	if got := selects(); len(got) != 2 || lastSelect(t, got) != "off" {
		t.Fatalf("want exactly one resend after selectResendInterval, got %d selects", len(got))
	}
	// A new target (station active again) is commanded at once.
	c.update(func(in *reconcile.Inputs) { in.StationActivity = "active"; in.SwitchSelected = "port1" })
	if got := selects(); len(got) != 3 || lastSelect(t, got) != "port4" {
		t.Fatalf("want an immediate select port4 for the new target, got %d selects", len(got))
	}
	if c.selectWarned {
		t.Fatal("a new target must start a new streak (selectWarned reset)")
	}
}

// radioOnlineClient builds a Client backed by a recording fake and a running worker, plus a
// drain helper that waits for all queued handler jobs to complete (FIFO over c.jobs). Used
// by the RadioOnline gate tests below, which drive the real onRadioState/onRadioStatus
// handlers (the AND of /status bridge liveness and /state.device_online radio-link liveness)
// rather than setting in.RadioOnline directly.
func radioOnlineClient(t *testing.T) (c *Client, antSwitchCmds func() []recordedMsg, drain func(), cancel context.CancelFunc) {
	t.Helper()
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"40m"}},
			Fallback: "fan-dipole",
		},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	c = &Client{
		client: fake, cfg: cfg, rec: reconcile.New(cfg),
		site: "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256), ctx: ctx, cancel: cancel,
	}
	go sharedmqtt.RunJobs(ctx, c.jobs)
	antSwitchCmds = func() []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		var out []recordedMsg
		for _, m := range record {
			if m.topic == "muehle/hf/ant-switch/cmd" {
				out = append(out, m)
			}
		}
		return out
	}
	drain = func() {
		done := make(chan struct{})
		sharedmqtt.Enqueue(c.jobs, func() { close(done) })
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not drain queued handler jobs in time")
		}
	}
	return c, antSwitchCmds, drain, cancel
}

func radioStateMsg(deviceOnline bool, band string) fakeMessage {
	return fakeMessage{
		topic:   "muehle/hf/radio/state",
		payload: []byte(`{"band":"` + band + `","freq_hz":14000000,"tx":"rx","device_online":` + boolStr(deviceOnline) + `}`),
	}
}

func radioStatusMsg(online bool) fakeMessage {
	v := "offline"
	if online {
		v = "online"
	}
	return fakeMessage{topic: "muehle/hf/radio/status", payload: []byte(v)}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// TestRadioOnlineRequiresDeviceOnline is the regression guard for the antennaselect half of
// the flexbridge frequency-chatter audit. /status is the broker LWT (bridge process
// liveness); it stays online while the radio link is down. The old code keyed RadioOnline
// on /status alone, so a bridge-up-but-radio-down state (flexbridge reconnecting, publishing
// /state with device_online=false and band="") trusted the stale/empty radio state and
// chattered the antenna to the fallback. RadioOnline must be the AND of bridge liveness and
// device_online (radio-link liveness): only when both are up may radio-derived fields be
// trusted (§10).
func TestRadioOnlineRequiresDeviceOnline(t *testing.T) {
	t.Run("bridge_up_radio_down_holds", func(t *testing.T) {
		c, antSwitchCmds, drain, cancel := radioOnlineClient(t)
		defer cancel()
		// Bridge online, but the radio link is down (device_online=false), band=20m.
		// Must NOT select: hold the last selection.
		c.onRadioStatus(nil, radioStatusMsg(true))
		c.onRadioState(nil, radioStateMsg(false, "20m"))
		drain()
		if got := antSwitchCmds(); len(got) != 0 {
			t.Errorf("bridge up + radio down: expected no ant-switch select (hold), got %d: %v", len(got), got)
		}
	})

	t.Run("bridge_up_radio_up_selects", func(t *testing.T) {
		c, antSwitchCmds, drain, cancel := radioOnlineClient(t)
		defer cancel()
		c.onRadioStatus(nil, radioStatusMsg(true))
		c.onRadioState(nil, radioStateMsg(true, "20m"))
		drain()
		got := antSwitchCmds()
		if len(got) != 1 {
			t.Fatalf("bridge up + radio up: expected 1 ant-switch select (20m->port4), got %d", len(got))
		}
		var p struct {
			Select string `json:"select"`
		}
		if err := json.Unmarshal(got[0].payload, &p); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if p.Select != "port4" {
			t.Errorf("select=%q, want port4", p.Select)
		}
	})

	t.Run("bridge_down_radio_up_holds", func(t *testing.T) {
		c, antSwitchCmds, drain, cancel := radioOnlineClient(t)
		defer cancel()
		// Radio link is up but the bridge LWT says offline (frozen retained snapshot).
		// Must hold — /status is the freshness gate (§10).
		c.onRadioStatus(nil, radioStatusMsg(false))
		c.onRadioState(nil, radioStateMsg(true, "20m"))
		drain()
		if got := antSwitchCmds(); len(got) != 0 {
			t.Errorf("bridge down + radio up: expected no select (hold), got %d", len(got))
		}
	})

	t.Run("empty_band_holds_even_when_online", func(t *testing.T) {
		c, antSwitchCmds, drain, cancel := radioOnlineClient(t)
		defer cancel()
		// Both live, but band is empty (flexbridge reconnect Reset, no slice yet).
		// Must hold — empty band is transient, not a fallback intent.
		c.onRadioStatus(nil, radioStatusMsg(true))
		c.onRadioState(nil, radioStateMsg(true, ""))
		drain()
		if got := antSwitchCmds(); len(got) != 0 {
			t.Errorf("empty band while online: expected no select (hold), got %d", len(got))
		}
	})

	t.Run("state_before_status_settles", func(t *testing.T) {
		// Retained delivery order is not guaranteed: /state may arrive before /status.
		// The intermediate (device online, bridge unknown) must hold, and the final
		// state after /status=online must select exactly once.
		c, antSwitchCmds, drain, cancel := radioOnlineClient(t)
		defer cancel()
		c.onRadioState(nil, radioStateMsg(true, "20m"))
		drain()
		if got := antSwitchCmds(); len(got) != 0 {
			t.Fatalf("after /state alone: expected hold (bridge liveness unknown), got %d", len(got))
		}
		c.onRadioStatus(nil, radioStatusMsg(true))
		drain()
		if got := antSwitchCmds(); len(got) != 1 {
			t.Errorf("after /status=online: expected 1 select total, got %d", len(got))
		}
	})

	t.Run("radio_drop_after_up_releases_to_hold", func(t *testing.T) {
		// Online and selected; then the radio link drops (device_online=false) while the
		// bridge stays up. RadioOnline must go false → no new select, and a subsequent
		// band change must NOT chatter while the radio is down.
		c, antSwitchCmds, drain, cancel := radioOnlineClient(t)
		defer cancel()
		c.onRadioStatus(nil, radioStatusMsg(true))
		c.onRadioState(nil, radioStateMsg(true, "20m"))
		drain()
		if got := antSwitchCmds(); len(got) != 1 {
			t.Fatalf("setup: expected 1 select, got %d", len(got))
		}
		// Radio link drops; switch still on port4 (matches last target), band unchanged.
		c.onRadioState(nil, radioStateMsg(false, "20m"))
		drain()
		if got := antSwitchCmds(); len(got) != 1 {
			t.Errorf("after radio drop: expected no new select, got %d", len(got))
		}
	})
}

// --- idle timeout (walk-away safety, §10) tests -----------------------------

// idleClient builds a client wired like radioOnlineClient but with an explicit idle
// timeout and a controllable lastActivity, so the idle-timeout logic can be exercised
// deterministically.
func idleClient(t *testing.T, timeout time.Duration) (c *Client, antSwitchCmds func() []recordedMsg, drain func(), cancel context.CancelFunc) {
	t.Helper()
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"40m"}},
			Fallback: "fan-dipole",
		},
		Idle: config.Idle{TimeoutMinutes: int(timeout / time.Minute)},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	c = &Client{
		client: fake, cfg: cfg, rec: reconcile.New(cfg),
		site: "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256), ctx: ctx, cancel: cancel,
		lastActivity: time.Now(),
	}
	go sharedmqtt.RunJobs(ctx, c.jobs)
	antSwitchCmds = func() []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		var out []recordedMsg
		for _, m := range record {
			if m.topic == "muehle/hf/ant-switch/cmd" {
				out = append(out, m)
			}
		}
		return out
	}
	lastIdleRecord = func() []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedMsg(nil), record...)
	}
	drain = func() {
		done := make(chan struct{})
		sharedmqtt.Enqueue(c.jobs, func() { close(done) })
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not drain queued handler jobs in time")
		}
	}
	return c, antSwitchCmds, drain, cancel
}

// radioStateMsgFreq is like radioStateMsg but with an explicit frequency, so a VFO change
// can be simulated.
func radioStateMsgFreq(deviceOnline bool, band string, freqHz int64) fakeMessage {
	return fakeMessage{
		topic:   "muehle/hf/radio/state",
		payload: []byte("{\"band\":\"" + band + "\",\"freq_hz\":" + strconv.FormatInt(freqHz, 10) + ",\"tx\":\"rx\",\"device_online\":" + boolStr(deviceOnline) + "}"),
	}
}

func TestIdleTimeoutGroundsAntenna(t *testing.T) {
	c, antSwitchCmds, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	// Radio online on 20m -> selects port4.
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	if got := antSwitchCmds(); len(got) != 1 {
		t.Fatalf("setup: expected 1 select, got %d", len(got))
	}
	// Simulate the idle timeout elapsing: lastActivity is now stale.
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	cmds := antSwitchCmds()
	if len(cmds) != 2 {
		t.Fatalf("expected 2 selects (port4 then off), got %d", len(cmds))
	}
	var p struct {
		Select string `json:"select"`
	}
	if err := json.Unmarshal(cmds[len(cmds)-1].payload, &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.Select != "off" {
		t.Errorf("last select=%q, want off", p.Select)
	}
	if c.in.StationActivity != "inactive" {
		t.Errorf("StationActivity=%q, want inactive", c.in.StationActivity)
	}
}

func TestIdleTimeoutNotElapsedKeepsActive(t *testing.T) {
	c, _, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	// lastActivity is recent (set by the activity detection above), so checkIdle must
	// NOT mark inactive.
	c.checkIdle()
	drain()
	if c.in.StationActivity == "inactive" {
		t.Errorf("StationActivity became inactive despite recent activity")
	}
}

func TestVFOChangeMarksActive(t *testing.T) {
	c, _, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	// Force idle.
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	if c.in.StationActivity != "inactive" {
		t.Fatalf("setup: expected inactive, got %q", c.in.StationActivity)
	}
	// A VFO change (14.0 -> 14.1 MHz) marks active again.
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14100000))
	drain()
	if c.in.StationActivity != "active" {
		t.Errorf("StationActivity=%q, want active after VFO change", c.in.StationActivity)
	}
}

func TestTXMarksActive(t *testing.T) {
	c, _, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	if c.in.StationActivity != "inactive" {
		t.Fatalf("setup: expected inactive, got %q", c.in.StationActivity)
	}
	// A transmit (tx="tx") marks active again, even with the same frequency.
	c.onRadioState(nil, fakeMessage{
		topic:   "muehle/hf/radio/state",
		payload: []byte("{\"band\":\"20m\",\"freq_hz\":14000000,\"tx\":\"tx\",\"device_online\":true}"),
	})
	drain()
	if c.in.StationActivity != "active" {
		t.Errorf("StationActivity=%q, want active after TX", c.in.StationActivity)
	}
}

func TestActivityAfterIdleReselects(t *testing.T) {
	c, antSwitchCmds, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	// Idle -> off.
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	// Activity (VFO change) -> re-select port4.
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14100000))
	drain()
	cmds := antSwitchCmds()
	if len(cmds) < 3 {
		t.Fatalf("expected at least 3 selects (port4, off, port4), got %d", len(cmds))
	}
	var p struct {
		Select string `json:"select"`
	}
	if err := json.Unmarshal(cmds[len(cmds)-1].payload, &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.Select != "port4" {
		t.Errorf("last select=%q, want port4", p.Select)
	}
}

// operatorHoldMsg builds an operator /cmd message like a console or HA would
// publish to muehle/hf/antenna-select/cmd.
func operatorHoldMsg(request string) fakeMessage {
	return fakeMessage{
		topic:   "muehle/hf/antenna-select/cmd",
		payload: []byte(`{"request":"` + request + `"}`),
	}
}

// TestOperatorHoldMarksActiveAndReselects: after the idle timeout grounds the
// antenna, an operator hold must work as a manual re-arm — even with the radio
// link down, where previously only a radio/state change could mark activity
// and Tier 1 (idle) silently overrode every operator command. The hold is
// evidence of presence; a later idle timeout re-grounds (walk-away safety).
func TestOperatorHoldMarksActiveAndReselects(t *testing.T) {
	c, antSwitchCmds, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	// Ground first: radio on 20m selects port4, then the idle timeout fires.
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	if got := antSwitchCmds(); len(got) != 2 {
		t.Fatalf("setup: expected 2 selects (port4, off), got %d", len(got))
	}
	// Radio bridge drops — the only other activity source is now dead.
	c.onRadioStatus(nil, radioStatusMsg(false))
	drain()

	// The operator asks for port6. Tier 2 (operator) must win over Tier 1.
	c.onOperatorCmd(nil, operatorHoldMsg("port6"))
	drain()
	if c.in.StationActivity != "active" {
		t.Errorf("StationActivity=%q, want active after operator hold", c.in.StationActivity)
	}
	if c.in.OperatorRequest != "port6" {
		t.Errorf("OperatorRequest=%q, want port6", c.in.OperatorRequest)
	}
	if !c.lastActivity.After(time.Now().Add(-time.Minute)) {
		t.Error("operator hold did not reset lastActivity (idle clock)")
	}
	cmds := antSwitchCmds()
	if len(cmds) != 3 {
		t.Fatalf("expected 3rd select (port6) from the hold, got %d", len(cmds))
	}
	var p struct {
		Select string `json:"select"`
	}
	if err := json.Unmarshal(cmds[len(cmds)-1].payload, &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.Select != "port6" {
		t.Errorf("select=%q, want port6", p.Select)
	}

	// The hold also re-arms the idle clock: an immediate checkIdle must not
	// re-ground (walk-away timeout restarts from the hold).
	c.checkIdle()
	drain()
	if c.in.StationActivity != "active" {
		t.Errorf("checkIdle marked inactive right after an operator hold")
	}
	if got := antSwitchCmds(); len(got) != 3 {
		t.Errorf("checkIdle after hold emitted extra selects (grounding): %d", len(got))
	}
}

// TestOperatorManualStandDownAccepted: the "manual" request is the operator
// stand-down — the reconciler records it as the active operator request but
// must not emit any select for it. Before the stand-down semantics existed it
// became a phantom-port hold that silently overrode auto selection forever
// (the 2026-09-23 "no antenna selected" incident).
func TestOperatorManualStandDownAccepted(t *testing.T) {
	c, antSwitchCmds, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	before := len(antSwitchCmds())

	c.onOperatorCmd(nil, operatorHoldMsg("manual"))
	drain()
	if c.in.OperatorRequest != "manual" {
		t.Errorf("OperatorRequest=%q, want manual", c.in.OperatorRequest)
	}
	if !c.lastActivity.After(time.Now().Add(-time.Minute)) {
		t.Error("manual stand-down did not reset lastActivity (a hold marks presence)")
	}
	if got := antSwitchCmds(); len(got) != before {
		t.Errorf("manual stand-down emitted selects: %d -> %d", before, len(got))
	}
}

// TestOperatorCmdRejectsUnknownRequest: a malformed request is dropped at the
// door — never a hold on a port no switch has. Unwired-but-physical ports
// (port2 has no antenna wired today) stay valid; out-of-range port numbers do
// not exist even physically.
func TestOperatorCmdRejectsUnknownRequest(t *testing.T) {
	c, _, drain, cancel := idleClient(t, time.Hour)
	defer cancel()

	c.onOperatorCmd(nil, operatorHoldMsg("banana"))
	drain()
	if c.in.OperatorRequest != "" {
		t.Errorf("OperatorRequest=%q, want \"\" (unknown request dropped)", c.in.OperatorRequest)
	}

	c.onOperatorCmd(nil, operatorHoldMsg("port2"))
	drain()
	if c.in.OperatorRequest != "port2" {
		t.Errorf("OperatorRequest=%q, want port2 (physical port accepted)", c.in.OperatorRequest)
	}

	c.onOperatorCmd(nil, operatorHoldMsg("port7"))
	drain()
	if c.in.OperatorRequest != "port2" {
		t.Errorf("OperatorRequest=%q, want port2 (port7 rejected)", c.in.OperatorRequest)
	}
}

// TestOperatorReleaseDoesNotMarkActive: the "auto" release withdraws the hold
// but is not evidence of presence — it must not reset the idle clock or
// re-activate a grounded station.
func TestOperatorReleaseDoesNotMarkActive(t *testing.T) {
	c, antSwitchCmds, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	if c.in.StationActivity != "inactive" {
		t.Fatalf("setup: expected inactive, got %q", c.in.StationActivity)
	}
	c.onOperatorCmd(nil, operatorHoldMsg("auto"))
	drain()
	// "auto" is stored verbatim (pre-existing behavior); holdActive treats it
	// as no hold, which is what the decision then reflects.
	if hold := c.in.OperatorRequest != "" && c.in.OperatorRequest != "auto"; hold {
		t.Errorf("OperatorRequest=%q, want \"auto\" (a release) after \"auto\" cmd", c.in.OperatorRequest)
	}
	if c.in.StationActivity != "inactive" {
		t.Errorf("StationActivity=%q, want still inactive after release", c.in.StationActivity)
	}
	if !c.lastActivity.Before(time.Now().Add(-time.Hour)) {
		t.Error("release reset lastActivity (should be untouched)")
	}
	if got := antSwitchCmds(); len(got) != 2 {
		t.Errorf("release emitted extra selects, got %d want 2", len(got))
	}
}

// lastIdleRecord returns every publish recorded by the most recent idleClient.
var lastIdleRecord func() []recordedMsg

type activityState struct {
	Activity     string `json:"activity"`
	LastActivity string `json:"last_activity"`
}

// selfStates returns the antenna-select /state payloads published so far.
func selfStates(t *testing.T) []activityState {
	t.Helper()
	var out []activityState
	for _, m := range lastIdleRecord() {
		if m.topic != "muehle/hf/antenna-select/state" {
			continue
		}
		var st activityState
		if err := json.Unmarshal(m.payload, &st); err != nil {
			t.Fatalf("unmarshal state: %v", err)
		}
		out = append(out, st)
	}
	return out
}

// TestStatePublishesActivity: /state carries activity (powerseq's idle standby
// trigger) and last_activity — absent until real activity, so a restart (the
// retained radio/state replay is only the baseline) never reads as fresh
// activity; re-published when the activity flips.
func TestStatePublishesActivity(t *testing.T) {
	c, _, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000)) // retained replay = baseline
	drain()
	sts := selfStates(t)
	if len(sts) == 0 {
		t.Fatal("no /state published")
	}
	if last := sts[len(sts)-1]; last.Activity != "active" || last.LastActivity != "" {
		t.Fatalf("after start: %+v, want active without last_activity", last)
	}

	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	sts = selfStates(t)
	if last := sts[len(sts)-1]; last.Activity != "inactive" {
		t.Fatalf("after idle timeout: %+v, want inactive", last)
	}

	before := time.Now()
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14075000)) // VFO change
	drain()
	sts = selfStates(t)
	last := sts[len(sts)-1]
	if last.Activity != "active" {
		t.Fatalf("after VFO change: %+v, want active", last)
	}
	ts, err := time.Parse(time.RFC3339Nano, last.LastActivity)
	if err != nil || ts.Before(before.Add(-time.Second)) {
		t.Fatalf("last_activity = %q (%v), want ~now", last.LastActivity, err)
	}

	// Further VFO steps while active do not re-publish /state.
	n := len(sts)
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14076000))
	drain()
	if got := len(selfStates(t)); got != n {
		t.Errorf("VFO step while active re-published /state (%d → %d)", n, got)
	}
}

// A radio link drop (flexbridge publishes device_online=false, freq_hz 0) and
// the reconnect (the same frequency again) is not activity: it must not reset
// the idle clock or wake a station in standby via powerseq. Regression for the
// SmartSDR/client-disconnect path behind the 2026-10-19 standby wake loop.
func TestRadioDisconnectReconnectIsNotActivity(t *testing.T) {
	c, _, drain, cancel := idleClient(t, time.Hour)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14305000))
	drain()
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	drain()
	if c.in.StationActivity != "inactive" {
		t.Fatalf("setup: expected inactive, got %q", c.in.StationActivity)
	}
	// Link down: freq_hz 0, then the reconnect on the same frequency.
	c.onRadioState(nil, radioStateMsgFreq(false, "", 0))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14305000))
	drain()
	if c.in.StationActivity != "inactive" || c.activitySeen {
		t.Fatalf("disconnect/reconnect counted as activity: activity=%q seen=%v", c.in.StationActivity, c.activitySeen)
	}
	// A SmartSDR client connecting with the link up: flexbridge resets to
	// freq_hz 0, then reports the new client's slice on another frequency.
	// That is a new baseline, not a VFO turn (2026-10-19 16:38).
	c.onRadioState(nil, radioStateMsgFreq(true, "unknown", 0))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14287000))
	drain()
	if c.in.StationActivity != "inactive" || c.activitySeen {
		t.Fatalf("client-connect slice reset counted as activity: activity=%q", c.in.StationActivity)
	}
	// A frequency reported while the link is down is not a VFO change either.
	c.onRadioState(nil, radioStateMsgFreq(false, "40m", 7100000))
	drain()
	if c.in.StationActivity != "inactive" {
		t.Fatalf("link-down frequency counted as activity")
	}
	// A real VFO change on a live link still counts.
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14100000))
	drain()
	if c.in.StationActivity != "active" {
		t.Errorf("StationActivity=%q, want active after a live VFO change", c.in.StationActivity)
	}
}

// --- antenna-mode lock (hf/ant-mode) tests -----------------------------------

// lockClient builds a recording client with band-follow (ultrabeam → ant-ctrl)
// and the tuner binding enabled, plus a per-topic view of what was published.
func lockClient(t *testing.T) (c *Client, sent func(topic string) []recordedMsg, drain func(), cancel context.CancelFunc) {
	t.Helper()
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "shari",
		MQTT: config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select", AntModeSlot: "ant-mode"},
		WiringMap: map[string]string{
			"port1": "dummy-load", "port4": "ultrabeam", "port6": "fan-dipole", "off": "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}, "fan-dipole": {"40m", "80m"}},
			Fallback: "fan-dipole",
		},
		BandFollow: config.BandFollow{Resource: "ultrabeam", Slot: "ant-ctrl"},
		TunerFollow: config.TunerFollow{
			Enabled: true, Slot: "tuner", Resource: "fan-dipole", ATUBands: []string{"80m"},
		},
		Idle: config.Idle{TimeoutMinutes: 60},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	c = &Client{
		client: fake, cfg: cfg, rec: reconcile.New(cfg),
		site: "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256), ctx: ctx, cancel: cancel,
		lastActivity: time.Now(),
	}
	go sharedmqtt.RunJobs(ctx, c.jobs)
	sent = func(topic string) []recordedMsg {
		mu.Lock()
		defer mu.Unlock()
		var out []recordedMsg
		for _, m := range record {
			if m.topic == topic {
				out = append(out, m)
			}
		}
		return out
	}
	drain = func() {
		done := make(chan struct{})
		sharedmqtt.Enqueue(c.jobs, func() { close(done) })
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not drain queued handler jobs in time")
		}
	}
	return c, sent, drain, cancel
}

const (
	topicAntSwitchCmd = "muehle/hf/ant-switch/cmd"
	topicAntCtrlCmd   = "muehle/hf/ant-ctrl/cmd"
	topicTunerCmd     = "muehle/hf/tuner/cmd"
	topicSelfState    = "muehle/hf/antenna-select/state"
)

func antModeMsg(payload string) fakeMessage {
	return fakeMessage{topic: "muehle/hf/ant-mode/state", payload: []byte(payload)}
}

const (
	stormLocked = `{"ant_mode":"storm","source":"auto","lock":{"seq":3,"ground":true,"retract":true,"park_az":175,"nudge":false},"phase":"parked"}`
	normalState = `{"ant_mode":"normal","source":"manual","phase":"idle"}`
)

func lastSelect(t *testing.T, msgs []recordedMsg) string {
	t.Helper()
	if len(msgs) == 0 {
		return ""
	}
	var p struct {
		Select string `json:"select"`
	}
	if err := json.Unmarshal(msgs[len(msgs)-1].payload, &p); err != nil {
		t.Fatalf("unmarshal select: %v", err)
	}
	return p.Select
}

func lastSource(t *testing.T, msgs []recordedMsg) string {
	t.Helper()
	if len(msgs) == 0 {
		return ""
	}
	var p struct {
		Source string `json:"source"`
	}
	if err := json.Unmarshal(msgs[len(msgs)-1].payload, &p); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	return p.Source
}

// TestAntModeLockGroundsAndUnlockRefollows: a storm lock grounds the switch and
// stops band-follow; on unlock the reconciler re-sends the SAME radio frequency
// to ant-ctrl (follow dedup reset) — that is what re-extends the Ultrabeam,
// since nothing else does after a retract.
func TestAntModeLockGroundsAndUnlockRefollows(t *testing.T) {
	c, sent, drain, cancel := lockClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	drain()
	if got := sent(topicAntCtrlCmd); len(got) != 1 {
		t.Fatalf("setup: expected 1 band-follow, got %d", len(got))
	}

	// Storm: ground, source lock, no band-follow.
	c.onAntModeState(nil, antModeMsg(stormLocked))
	drain()
	if got := lastSelect(t, sent(topicAntSwitchCmd)); got != "off" {
		t.Fatalf("locked: last select=%q, want off", got)
	}
	if got := lastSource(t, sent(topicSelfState)); got != reconcile.SourceLock {
		t.Errorf("locked: /state.source=%q, want lock", got)
	}
	// The switch reports off; the radio keeps reporting (a VFO change, even) —
	// still no band-follow and no tuner follow while locked.
	tunerBefore := len(sent(topicTunerCmd))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"off","settled":true}`)})
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14080000))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	drain()
	if got := sent(topicAntCtrlCmd); len(got) != 1 {
		t.Fatalf("locked: band-follow emitted (%d ant-ctrl cmds, want 1)", len(got))
	}
	if got := len(sent(topicTunerCmd)); got != tunerBefore {
		t.Errorf("locked: tuner follow emitted (%d → %d)", tunerBefore, got)
	}

	// Unlock on the unchanged frequency: select back to port4 AND re-send the
	// same frequency (the dedup would otherwise swallow it).
	c.onAntModeState(nil, antModeMsg(normalState))
	drain()
	if got := lastSelect(t, sent(topicAntSwitchCmd)); got != "port4" {
		t.Errorf("unlocked: last select=%q, want port4", got)
	}
	got := sent(topicAntCtrlCmd)
	if len(got) != 2 {
		t.Fatalf("unlocked: expected the frequency re-sent (2 ant-ctrl cmds), got %d", len(got))
	}
	var f struct {
		Action string `json:"action"`
		FreqHz int64  `json:"freq_hz"`
	}
	if err := json.Unmarshal(got[1].payload, &f); err != nil {
		t.Fatalf("unmarshal follow: %v", err)
	}
	if f.Action != "frequency" || f.FreqHz != 14074000 {
		t.Errorf("unlock follow = %+v, want frequency 14074000", f)
	}
	if got := lastSource(t, sent(topicSelfState)); got != reconcile.SourceAuto {
		t.Errorf("unlocked: /state.source=%q, want auto", got)
	}
}

// TestAntModeLockBeatsManualAndUnlockRestoresIt: the lock grounds even in the
// operator's manual stand-down; when it ends, manual is in force again (no
// select, no follow).
func TestAntModeLockBeatsManualAndUnlockRestoresIt(t *testing.T) {
	c, sent, drain, cancel := lockClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port6","settled":true}`)})
	c.onOperatorCmd(nil, operatorHoldMsg(reconcile.RequestManual))
	drain()
	selects, follows := len(sent(topicAntSwitchCmd)), len(sent(topicAntCtrlCmd))

	c.onAntModeState(nil, antModeMsg(stormLocked))
	drain()
	if got := sent(topicAntSwitchCmd); len(got) != selects+1 || lastSelect(t, got) != "off" {
		t.Fatalf("lock in manual: want one select off, got %d new (last %q)", len(got)-selects, lastSelect(t, got))
	}
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"off","settled":true}`)})
	c.onAntModeState(nil, antModeMsg(normalState))
	drain()
	if got := len(sent(topicAntSwitchCmd)); got != selects+1 {
		t.Errorf("unlock in manual: the reconciler moved the switch (%d selects, want %d)", got, selects+1)
	}
	if got := len(sent(topicAntCtrlCmd)); got != follows {
		t.Errorf("unlock in manual: band-follow emitted (%d → %d)", follows, got)
	}
	if got := lastSource(t, sent(topicSelfState)); got != reconcile.SourceOperator {
		t.Errorf("unlock in manual: /state.source=%q, want operator", got)
	}
}

// TestAntModeMalformedKeepsLastKnown: a malformed ant-mode/state never unlocks
// (nor locks); an empty payload (retained topic cleared) reads as normal.
func TestAntModeMalformedKeepsLastKnown(t *testing.T) {
	c, sent, drain, cancel := lockClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	c.onAntModeState(nil, antModeMsg(stormLocked))
	drain()
	selects := len(sent(topicAntSwitchCmd))

	for _, bad := range []string{`{not json`, `{"ant_mode":"hurricane"}`, `{"ant_mode":"storm","lock":{"park_az":999}}`} {
		c.onAntModeState(nil, antModeMsg(bad))
		drain()
		if !c.in.Locked || !c.in.LockGround {
			t.Fatalf("malformed %q unlocked the station", bad)
		}
	}
	if got := len(sent(topicAntSwitchCmd)); got != selects {
		t.Errorf("malformed payloads moved the switch (%d → %d)", selects, got)
	}

	// Cleared retained topic = normal (rollout rule).
	c.onAntModeState(nil, antModeMsg(""))
	drain()
	if c.in.Locked {
		t.Error("empty ant-mode/state should read as normal")
	}

	// And malformed while unlocked does not lock.
	c.onAntModeState(nil, antModeMsg(`[]`))
	drain()
	if c.in.Locked {
		t.Error("malformed ant-mode/state locked an unlocked station")
	}
}

// TestAntModeLockIsNotActivity: entering and leaving a lock leaves the idle
// bookkeeping alone — no activity mark, no last_activity, idle clock untouched
// — and the idle timeout still flips /state.activity under the lock (powerseq
// keys standby on it).
func TestAntModeLockIsNotActivity(t *testing.T) {
	c, sent, drain, cancel := lockClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	drain()
	stale := time.Now().Add(-2 * time.Hour)
	c.lastActivity = stale
	c.checkIdle()
	drain()
	if c.in.StationActivity != "inactive" {
		t.Fatalf("setup: expected inactive, got %q", c.in.StationActivity)
	}

	c.onAntModeState(nil, antModeMsg(stormLocked))
	drain()
	c.onAntModeState(nil, antModeMsg(normalState))
	drain()
	c.onAntModeState(nil, antModeMsg(stormLocked))
	drain()
	if c.in.StationActivity != "inactive" || c.activitySeen || !c.lastActivity.Equal(stale) {
		t.Fatalf("lock counted as activity: activity=%q seen=%v lastActivity moved=%v",
			c.in.StationActivity, c.activitySeen, !c.lastActivity.Equal(stale))
	}
	for _, m := range sent(topicSelfState) {
		var st struct {
			Activity     string `json:"activity"`
			LastActivity string `json:"last_activity"`
		}
		if err := json.Unmarshal(m.payload, &st); err != nil {
			t.Fatalf("unmarshal state: %v", err)
		}
		if st.LastActivity != "" {
			t.Errorf("/state carried last_activity %q without real activity", st.LastActivity)
		}
	}
	if got := lastSource(t, sent(topicSelfState)); got != reconcile.SourceLock {
		t.Errorf("locked + idle: /state.source=%q, want lock (lock outranks idle)", got)
	}
}

// TestAntModeHandlerDefersReconcile: the ant-mode handler only parses on the
// paho goroutine; the reconcile/publish runs on the worker.
func TestAntModeHandlerDefersReconcile(t *testing.T) {
	var calls int32
	fake := fakePaho{pub: func(string, byte, bool, any) paho.Token {
		atomic.AddInt32(&calls, 1)
		return okToken{}
	}}
	c := &Client{
		client: fake, rec: reconcile.New(config.Config{}),
		site: "s", station: "st", slot: "sl",
		jobs: make(chan func(), 256),
	}
	c.onAntModeState(nil, antModeMsg(stormLocked))
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("onAntModeState published inline (%d call(s))", got)
	}
	if len(c.jobs) != 1 {
		t.Fatalf("expected 1 queued job, got %d", len(c.jobs))
	}
}

func antCtrlStateMsg(deviceOnline, retracted bool) fakeMessage {
	return fakeMessage{
		topic:   "muehle/hf/ant-ctrl/state",
		payload: []byte(`{"freq_hz":14074000,"band":"20m","device_online":` + boolStr(deviceOnline) + `,"retracted":` + boolStr(retracted) + `}`),
	}
}

func followFreqs(t *testing.T, msgs []recordedMsg) []int64 {
	t.Helper()
	var out []int64
	for _, m := range msgs {
		var f struct {
			FreqHz int64 `json:"freq_hz"`
		}
		if err := json.Unmarshal(m.payload, &f); err != nil {
			t.Fatalf("unmarshal follow: %v", err)
		}
		out = append(out, f.FreqHz)
	}
	return out
}

// TestUnlockReextendSurvivesControllerOffline is the regression for the lost
// re-extend: a storm ends while the station is idle (target off, nothing
// sent), the operator wakes it with a VFO turn while powerseq still has the
// antenna power — and so the RCU-06 — off. ultrabridge drops that frequency
// (device offline) and never re-applies it, so the band-follow must be re-sent
// when ant-ctrl reports the controller back with the elements still retracted.
func TestUnlockReextendSurvivesControllerOffline(t *testing.T) {
	c, sent, drain, cancel := lockClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	c.onFollowState(nil, antCtrlStateMsg(true, false))
	drain()

	// Storm: the elements retract; the station goes idle meanwhile and
	// powerseq standby switches the antenna power (RCU-06) off.
	c.onAntModeState(nil, antModeMsg(stormLocked))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"off","settled":true}`)})
	c.onFollowState(nil, antCtrlStateMsg(true, true))
	drain()
	c.lastActivity = time.Now().Add(-2 * time.Hour)
	c.checkIdle()
	c.onFollowState(nil, antCtrlStateMsg(false, true))
	drain()

	// Unlock while idle: target stays off, nothing to follow yet.
	c.onAntModeState(nil, antModeMsg(normalState))
	drain()
	before := len(sent(topicAntCtrlCmd))

	// Wake: a VFO turn. The follow goes out while the RCU-06 is still off.
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14080000))
	drain()
	if got := followFreqs(t, sent(topicAntCtrlCmd)[before:]); len(got) != 1 || got[0] != 14080000 {
		t.Fatalf("wake: follows=%v, want [14080000]", got)
	}

	// An unchanged offline report re-sends nothing (no edge).
	c.onFollowState(nil, antCtrlStateMsg(false, true))
	drain()
	if got := len(sent(topicAntCtrlCmd)) - before; got != 1 {
		t.Fatalf("offline repeat: %d follows, want 1", got)
	}

	// The RCU-06 comes back, still retracted: the frequency is re-sent.
	c.onFollowState(nil, antCtrlStateMsg(true, true))
	drain()
	if got := followFreqs(t, sent(topicAntCtrlCmd)[before:]); len(got) != 2 || got[1] != 14080000 {
		t.Fatalf("controller back retracted: follows=%v, want the frequency re-sent", got)
	}

	// Extended now: the re-extend is confirmed. A later controller outage (or
	// an operator retract) must not make the reconciler re-send anything.
	c.onFollowState(nil, antCtrlStateMsg(true, false))
	c.onFollowState(nil, antCtrlStateMsg(true, true))
	c.onFollowState(nil, antCtrlStateMsg(false, true))
	c.onFollowState(nil, antCtrlStateMsg(true, true))
	drain()
	if got := len(sent(topicAntCtrlCmd)) - before; got != 2 {
		t.Errorf("after re-extend confirmed: %d follows, want 2 (no re-send)", got)
	}
}

// TestControllerBackOnlineWithoutUnlockSendsNothing: an RCU-06 reconnect with
// no unlock re-extend pending (e.g. an operator retract) re-sends nothing.
func TestControllerBackOnlineWithoutUnlockSendsNothing(t *testing.T) {
	c, sent, drain, cancel := lockClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	c.onFollowState(nil, antCtrlStateMsg(true, true))
	c.onFollowState(nil, antCtrlStateMsg(false, true))
	c.onFollowState(nil, antCtrlStateMsg(true, true))
	drain()
	if got := len(sent(topicAntCtrlCmd)); got != 1 {
		t.Errorf("%d follows, want 1 (the initial one only)", got)
	}
}

// TestFollowStateHandlerDefersReconcile: the band-follow controller state handler only
// parses on the paho goroutine; the work runs on the worker.
func TestFollowStateHandlerDefersReconcile(t *testing.T) {
	var calls int32
	fake := fakePaho{pub: func(string, byte, bool, any) paho.Token {
		atomic.AddInt32(&calls, 1)
		return okToken{}
	}}
	c := &Client{
		client: fake, rec: reconcile.New(config.Config{}),
		site: "s", station: "st", slot: "sl",
		jobs: make(chan func(), 256),
	}
	c.onFollowState(nil, antCtrlStateMsg(true, true))
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("onFollowState published inline (%d call(s))", got)
	}
	if len(c.jobs) != 1 {
		t.Fatalf("expected 1 queued job, got %d", len(c.jobs))
	}
}

func antCtrlLockedStateMsg(deviceOnline, retracted bool, lock string) fakeMessage {
	return fakeMessage{
		topic: "muehle/hf/ant-ctrl/state",
		payload: []byte(`{"freq_hz":14074000,"band":"20m","device_online":` + boolStr(deviceOnline) +
			`,"retracted":` + boolStr(retracted) + `,"lock":"` + lock + `"}`),
	}
}

// stormRetractedOnline drives a client into a storm with the elements
// retracted and the RCU-06 online (ultrabridge reporting lock "storm"), the
// switch grounded, on 20 m (Ultrabeam, band-follow active).
func stormRetractedOnline(t *testing.T) (c *Client, sent func(string) []recordedMsg, drain func(), cancel context.CancelFunc) {
	t.Helper()
	c, sent, drain, cancel = lockClient(t)
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	c.onFollowState(nil, antCtrlLockedStateMsg(true, false, ""))
	drain()
	c.onAntModeState(nil, antModeMsg(stormLocked))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"off","settled":true}`)})
	c.onFollowState(nil, antCtrlLockedStateMsg(true, true, "storm"))
	drain()
	return c, sent, drain, cancel
}

// ageReextendStall moves the stall onset back past the grace period (the
// periodic tick, checkIdle, is what fires the re-send).
func ageReextendStall(t *testing.T, c *Client, drain func()) {
	t.Helper()
	drain()
	sharedmqtt.Enqueue(c.jobs, func() {
		c.mu.Lock()
		if !c.reextendStallSince.IsZero() {
			c.reextendStallSince = time.Now().Add(-2 * reextendStallGrace)
		}
		c.mu.Unlock()
	})
	drain()
	c.checkIdle()
	drain()
}

// TestUnlockReextendRefusedUnderStaleLockIsResent is the regression for the
// mirror-ordering loss: the unlock frequency reaches ultrabridge while it still
// holds the lock (bridge reconnect replays retained in tree order; a scmino
// restart replays its persisted locked ant-mode/state), so it is refused and
// cleared. ultrabridge then unlocks and reports device_online, retracted, lock
// "" — no device_online edge. Once that has stood for the grace period, the
// frequency is re-sent, once.
func TestUnlockReextendRefusedUnderStaleLockIsResent(t *testing.T) {
	c, sent, drain, cancel := stormRetractedOnline(t)
	defer cancel()

	c.onAntModeState(nil, antModeMsg(normalState))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	drain()
	before := len(sent(topicAntCtrlCmd))
	if got := followFreqs(t, sent(topicAntCtrlCmd)); got[len(got)-1] != 14074000 || before != 2 {
		t.Fatalf("unlock: follows=%v, want the frequency re-sent once", got)
	}

	// ultrabridge refused it (still locked), then unlocks: online, retracted, no lock.
	c.onFollowState(nil, antCtrlLockedStateMsg(true, true, "storm"))
	c.onFollowState(nil, antCtrlLockedStateMsg(true, true, ""))
	drain()
	if got := len(sent(topicAntCtrlCmd)); got != before {
		t.Fatalf("re-sent before the grace period: %d follows, want %d", got, before)
	}

	ageReextendStall(t, c, drain)
	got := followFreqs(t, sent(topicAntCtrlCmd)[before:])
	if len(got) != 1 || got[0] != 14074000 {
		t.Fatalf("stalled unlock re-extend: follows=%v, want [14074000]", got)
	}

	// One stall re-send per unlock: a still-retracted controller does not loop.
	ageReextendStall(t, c, drain)
	ageReextendStall(t, c, drain)
	if got := len(sent(topicAntCtrlCmd)) - before; got != 1 {
		t.Errorf("stall re-send repeated: %d re-sends, want 1", got)
	}
}

// TestUnlockReextendAcceptedNoStallResend: the normal unlock — ultrabridge
// reports the lock cleared while still retracted, then accepts the frequency
// (retracted false). No extra re-send, however long the clock runs.
func TestUnlockReextendAcceptedNoStallResend(t *testing.T) {
	c, sent, drain, cancel := stormRetractedOnline(t)
	defer cancel()

	c.onAntModeState(nil, antModeMsg(normalState))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	c.onFollowState(nil, antCtrlLockedStateMsg(true, true, ""))
	c.onFollowState(nil, antCtrlLockedStateMsg(true, false, ""))
	drain()
	before := len(sent(topicAntCtrlCmd))
	ageReextendStall(t, c, drain)
	if got := len(sent(topicAntCtrlCmd)); got != before {
		t.Errorf("accepted re-extend re-sent: %d follows, want %d", got, before)
	}
}

// TestUnlockReextendNoResendWhileControllerLocked: while the controller still
// reports its lock, a re-send would only be refused again — nothing is sent;
// once it reports the lock cleared, the grace starts from there.
func TestUnlockReextendNoResendWhileControllerLocked(t *testing.T) {
	c, sent, drain, cancel := stormRetractedOnline(t)
	defer cancel()

	c.onAntModeState(nil, antModeMsg(normalState))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	drain()
	before := len(sent(topicAntCtrlCmd))
	c.onFollowState(nil, antCtrlLockedStateMsg(true, true, "storm"))
	ageReextendStall(t, c, drain)
	ageReextendStall(t, c, drain)
	if got := len(sent(topicAntCtrlCmd)); got != before {
		t.Fatalf("re-sent while the controller reports its lock: %d follows, want %d", got, before)
	}

	c.onFollowState(nil, antCtrlLockedStateMsg(true, true, ""))
	drain()
	if got := len(sent(topicAntCtrlCmd)); got != before {
		t.Fatalf("re-sent on the lock-clear report without grace: %d, want %d", got, before)
	}
	ageReextendStall(t, c, drain)
	if got := len(sent(topicAntCtrlCmd)) - before; got != 1 {
		t.Errorf("after the controller unlocked: %d re-sends, want 1", got)
	}
}

// TestRetractedWithoutUnlockNoStallResend: an operator retract in normal mode
// (no unlock re-extend pending) is never undone by the stall check.
func TestRetractedWithoutUnlockNoStallResend(t *testing.T) {
	c, sent, drain, cancel := lockClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsgFreq(true, "20m", 14074000))
	c.onAntSwitchState(nil, fakeMessage{topic: "muehle/hf/ant-switch/state", payload: []byte(`{"selected":"port4","settled":true}`)})
	c.onFollowState(nil, antCtrlLockedStateMsg(true, true, ""))
	drain()
	before := len(sent(topicAntCtrlCmd))
	ageReextendStall(t, c, drain)
	if got := len(sent(topicAntCtrlCmd)); got != before {
		t.Errorf("operator retract undone: %d follows, want %d", got, before)
	}
}

// TestTunerInlineResendOnMismatch: the reconciler sends set_inline once, then re-sends
// it while <tuner>/state reports the other state — tunerRetryGap apart, at most
// tunerRetryMax times, never while the tuner keys or tunes, and never after
// tunerVerifyWindow (an operator press then stands).
func TestTunerInlineResendOnMismatch(t *testing.T) {
	var (
		mu     sync.Mutex
		record []recordedMsg
	)
	cfg := config.Config{
		Location: "bauwagen", Host: "scmino",
		MQTT:      config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{"port3": "vertical", "port6": "fan-dipole", "off": "grounded"},
		BandPolicy: config.BandPolicy{
			Bands:    map[string][]string{"vertical": {"30m", "40m"}},
			Fallback: "fan-dipole",
		},
		TunerFollow: config.TunerFollow{Enabled: true, Slot: "tuner", Resource: "fan-dipole",
			Resources: []string{"vertical"}, ATUBands: []string{"30m"}},
	}
	fake := fakePaho{pub: func(topic string, qos byte, retained bool, payload any) paho.Token {
		b, _ := payload.([]byte)
		mu.Lock()
		record = append(record, recordedMsg{topic, qos, retained, b})
		mu.Unlock()
		return okToken{}
	}}
	now := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	c := &Client{
		client: fake, cfg: cfg, rec: reconcile.New(cfg),
		site: "muehle", station: "hf", slot: "antenna-select",
		jobs: make(chan func(), 256),
		now:  func() time.Time { return now },
	}
	tunerCmds := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, m := range record {
			if m.topic == "muehle/hf/tuner/cmd" {
				n++
			}
		}
		return n
	}
	band := "40m"
	radio := func(in *reconcile.Inputs) {
		in.RadioOnline = true
		in.RadioBand = band
		in.RadioTX = reconcile.TXReceive
		in.StationActivity = "active"
		in.SwitchSelected = "port3"
	}
	tuner := func(inline, busy bool) {
		c.update(func(in *reconcile.Inputs) {
			radio(in)
			c.tunerSeen, c.tunerInline, c.tunerOnline, c.tunerBusy = true, inline, true, busy
		})
	}

	c.update(radio) // 40m on the vertical: bypass sent once
	if n := tunerCmds(); n != 1 {
		t.Fatalf("first intent: %d tuner/cmd, want 1", n)
	}
	tuner(true, false) // tuner still in line, but within tunerRetryGap: no re-send yet
	if n := tunerCmds(); n != 1 {
		t.Fatalf("inside retry gap: %d tuner/cmd, want 1", n)
	}
	now = now.Add(tunerRetryGap)
	tuner(true, true) // busy (ptt/settling): no re-send
	if n := tunerCmds(); n != 1 {
		t.Fatalf("tuner busy: %d tuner/cmd, want 1", n)
	}
	for i := 1; i <= tunerRetryMax+1; i++ {
		tuner(true, false)
		want := 1 + min(i, tunerRetryMax)
		if n := tunerCmds(); n != want {
			t.Fatalf("retry %d: %d tuner/cmd, want %d", i, n, want)
		}
		now = now.Add(tunerRetryGap)
	}
	tuner(false, false) // the tuner followed: nothing more

	// A new intent (30m: in line) restarts the count; after the window nothing re-sends.
	band = "30m"
	c.update(radio)
	base := tunerCmds()
	if base != 5 {
		t.Fatalf("30m intent: %d tuner/cmd, want 5", base)
	}
	now = now.Add(tunerVerifyWindow + time.Second)
	tuner(false, false) // operator BYPASS after the window: stands
	if n := tunerCmds(); n != base {
		t.Errorf("after the verify window: %d tuner/cmd, want %d", n, base)
	}
}
