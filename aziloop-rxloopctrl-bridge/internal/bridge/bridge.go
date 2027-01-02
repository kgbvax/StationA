// Package bridge owns the canonical state of the receive loop and translates
// the AziLoop (internal/aziloop) into the three planes of the station
// integration model (slot muehle/hf/rx-loop-ctrl). It also runs the /cmd
// intents set_az, set_pattern, set_preamp, set_attenuator and set_power.
package bridge

import (
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"time"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"aziloop-rxloopctrl-bridge/internal/aziloop"
)

// Patterns of the receive antenna on the bus. The names say what the antenna
// does, so another loop controller can use them too.
const (
	PatternCardioid      = "cardioid"      // one direction (K9AY mode)
	PatternBidirectional = "bidirectional" // two directions (Loop mode)
)

// azStep is the heading step of the DF-72 in degrees.
const azStep = 5

// Commander is the control surface that /cmd drives. *aziloop.Device is the
// real one.
type Commander interface {
	SetAzimuth(az int) error
	SetMode(mode string) error
	SetPreamp(on bool) error
	SetAttenuator(db int) error
	SetPower(on bool) error
}

// Config is the part of the configuration that the bridge needs.
type Config struct {
	Site, Station, Slot string
	Location, Host      string
	DeviceModel         string
	DeviceLink          string
	// RxInput is the radio input (select_rx of hf/radio) with the loop.
	// RxInputMain is the input with the transmit antenna.
	RxInput, RxInputMain string
}

// Logger is the logging surface of the bridge.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// state is /state without its ts. It is comparable: the bridge publishes
// only a changed state.
type state struct {
	Az      int    `json:"az"`
	Pattern string `json:"pattern,omitempty"`
	Power   bool   `json:"power"`
	Preamp  bool   `json:"preamp"`
	AttenDB int    `json:"atten_db"`
	// Isolated is true while the attenuator disconnects the receiver.
	// AttenDB is then 0 and has no meaning.
	Isolated     bool   `json:"isolated"`
	RxInput      string `json:"rx_input,omitempty"`
	RxInputMain  string `json:"rx_input_main,omitempty"`
	DeviceOnline bool   `json:"device_online"`
	Error        string `json:"error,omitempty"`
}

// Bridge publishes the state of the loop and runs the commands.
type Bridge struct {
	cfg Config
	pub sharedmqtt.Publisher
	cmd Commander
	log Logger

	mu   sync.Mutex
	st   state
	sent bool // false until the first state went out
}

// New makes a Bridge.
func New(cfg Config, cmd Commander, pub sharedmqtt.Publisher, log Logger) *Bridge {
	return &Bridge{cfg: cfg, cmd: cmd, pub: pub, log: log, st: state{RxInput: cfg.RxInput, RxInputMain: cfg.RxInputMain}}
}

// HandleStatus takes a status of the AziLoop.
func (b *Bridge) HandleStatus(s aziloop.Status) {
	pattern := PatternCardioid
	if s.Mode == aziloop.ModeLoop {
		pattern = PatternBidirectional
	}
	b.update(func(st *state) {
		st.Az, st.Pattern, st.Power, st.Preamp = s.Az, pattern, s.Power, s.Preamp
		st.AttenDB, st.Isolated = s.AttenDB, s.Isolated
		st.DeviceOnline, st.Error = true, ""
	})
}

// SetOffline says that the AziLoop does not answer. The last values stay,
// and device_online marks them as old.
func (b *Bridge) SetOffline(why string) {
	b.update(func(st *state) { st.DeviceOnline, st.Error = false, why })
}

func (b *Bridge) update(f func(*state)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := b.st
	f(&next)
	if b.sent && next == b.st {
		return
	}
	b.st, b.sent = next, true
	b.publishLocked()
}

// RepublishState sends the last state again after a reconnect to the
// broker. Before the first state it does nothing.
func (b *Bridge) RepublishState() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sent {
		b.publishLocked()
	}
}

func (b *Bridge) publishLocked() {
	p, err := json.Marshal(struct {
		TS string `json:"ts"`
		state
	}{time.Now().UTC().Format(time.RFC3339), b.st})
	if err != nil {
		b.log.Errorf("marshal state: %v", err)
		return
	}
	_ = b.pub.Publish(schema.StateTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot), true, p)
}

// HandleCommand runs one /cmd payload. A bad payload and a command while the
// AziLoop does not answer are logged and dropped. Nothing is kept for later.
func (b *Bridge) HandleCommand(p []byte) {
	var c struct {
		Action string          `json:"action"`
		Value  json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(p, &c); err != nil {
		b.log.Warnf("cmd: parse: %v", err)
		return
	}
	if err := b.run(c.Action, c.Value); err != nil {
		b.log.Warnf("cmd %s %s: %v", c.Action, c.Value, err)
		return
	}
	b.log.Infof("cmd %s %s", c.Action, c.Value)
}

func (b *Bridge) run(action string, value json.RawMessage) error {
	var n float64
	var on bool
	var word string
	into := map[string]any{
		"set_az": &n, "set_attenuator": &n,
		"set_preamp": &on, "set_power": &on,
		"set_pattern": &word,
	}[action]
	if into == nil {
		return fmt.Errorf("unknown action")
	}
	if len(value) == 0 || string(value) == "null" {
		return fmt.Errorf("no value")
	}
	if err := json.Unmarshal(value, into); err != nil {
		return fmt.Errorf("bad value: %w", err)
	}
	switch action {
	case "set_az":
		if n < 0 || n > 360 {
			return fmt.Errorf("the heading is not 0 to 360")
		}
		return b.cmd.SetAzimuth(int(math.Round(n/azStep)) * azStep % 360)
	case "set_attenuator":
		if n != math.Trunc(n) || !aziloop.ValidAtten(int(n)) {
			return fmt.Errorf("the attenuator is not 0, 6, 12 or 18")
		}
		return b.cmd.SetAttenuator(int(n))
	case "set_preamp":
		return b.cmd.SetPreamp(on)
	case "set_power":
		return b.cmd.SetPower(on)
	}
	switch word {
	case PatternCardioid:
		return b.cmd.SetMode(aziloop.ModeK9AY)
	case PatternBidirectional:
		return b.cmd.SetMode(aziloop.ModeLoop)
	}
	return fmt.Errorf("the pattern is not %s or %s", PatternCardioid, PatternBidirectional)
}

type obj = map[string]any

// PublishMeta publishes the birth certificate.
func (b *Bridge) PublishMeta() {
	set := func(action, typ string) obj { return obj{"action": action, "value_key": "value", "value_type": typ} }
	p, err := json.Marshal(obj{
		"schema": "1.0", "role": "rx-loop-ctrl",
		"device": obj{"model": b.cfg.DeviceModel},
		"link":   b.cfg.DeviceLink, "location": b.cfg.Location, "host": b.cfg.Host,
		"capabilities": obj{
			"az_step":        azStep,
			"patterns":       []string{PatternCardioid, PatternBidirectional},
			"preamp":         true,
			"attenuators_db": []int{0, 6, 12, 18},
		},
		"expose": obj{
			"device": obj{"name": "HF RX loop", "model": b.cfg.DeviceModel, "manufacturer": "QuietRadio"},
			"fields": []obj{
				{"key": "az", "name": "Heading", "type": "number", "unit": "°", "min": 0, "max": 355, "step": azStep, "writable": true, "command": set("set_az", "int")},
				{"key": "pattern", "name": "Pattern", "type": "enum", "options_ref": "patterns", "writable": true, "command": set("set_pattern", "string")},
				{"key": "preamp", "name": "Preamp", "type": "boolean", "writable": true, "command": set("set_preamp", "bool")},
				{"key": "atten_db", "name": "Attenuator", "type": "number", "unit": "dB", "min": 0, "max": 18, "step": 6, "writable": true, "command": set("set_attenuator", "int")},
				{"key": "power", "name": "Loop unit power", "type": "boolean", "writable": true, "command": set("set_power", "bool")},
				{"key": "isolated", "name": "Receiver isolated", "type": "boolean"},
				{"key": "device_online", "name": "Device Online", "type": "boolean"},
			},
		},
	})
	if err != nil {
		b.log.Errorf("marshal meta: %v", err)
		return
	}
	_ = b.pub.Publish(schema.MetaTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot), true, p)
}
