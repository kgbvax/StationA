// Package bridge owns the canonical `power` slot state model and the
// /meta /state /cmd surfaces for one Shelly plug. shelly-power-bridge runs one
// SlotBridge per configured [[slot]], each with its own paho client + LWT, so a
// process death takes every fronted slot offline with no stale-online gap.
package bridge

import (
	"encoding/json"
	"math"
	"sync"
	"time"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"
)

// Commander is the relay-control surface the bridge drives from /cmd. The
// shelly command path implements it; tests use a fake.
type Commander interface {
	// SetPower asserts (on=true) or releases (on=false) the Shelly's relay 0.
	// Fire-and-observe: the resulting native status announce is the
	// confirmation, not the return of this call.
	SetPower(on bool) error
}

// Config is the subset of config one SlotBridge needs.
type Config struct {
	Site         string // e.g. "muehle"
	Station      string // e.g. "power"
	Slot         string // e.g. "master" | "psu-13v8"
	Location     string // physical location label, published in /meta
	Host         string // compute node, published in /meta
	AvailTopic   string // <site>/<station>/<slot>/status (LWT topic)
	DeviceModel  string
	DeviceSerial string
	FailSafe     string   // "on" | "off" — published in capabilities
	Feeds        []string // downstream slots this supply powers (psu-13v8 only)

	// Commander executes /cmd intent. May be nil (read-only deploy).
	Commander Commander
}

// Logger is the minimal logging surface the bridge uses.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Debugf(format string, args ...any)
}

// powerState is the canonical `power` slot state (integration model §7.0).
type powerState struct {
	Power        string `json:"power"` // on | off (actual, read back from the Shelly)
	DeviceOnline bool   `json:"device_online"`
	Error        string `json:"error,omitempty"`
	// apower is the active power draw in whole watts, valid when hasApower
	// (Gen2+ only). Published as /state.apower by stateEnvelope; kept as
	// plain values so the change dedup (st != b.last) compares them.
	apower    float64
	hasApower bool
}

// metaPayload is the JSON shape published to <slot>/meta (retained birth cert).
type metaPayload struct {
	Schema       string           `json:"schema"`
	Role         string           `json:"role"`
	Device       metaDevice       `json:"device"`
	Link         string           `json:"link,omitempty"`
	Location     string           `json:"location,omitempty"`
	Host         string           `json:"host,omitempty"`
	Capabilities metaCapabilities `json:"capabilities"`
	Expose       *metaExpose      `json:"expose,omitempty"`
}

type metaDevice struct {
	Model  string `json:"model"`
	Serial string `json:"serial"`
}

type metaCapabilities struct {
	FailSafe string   `json:"fail_safe"` // "on" | "off"
	Feeds    []string `json:"feeds,omitempty"`
}

// metaExpose is the consumer-neutral field surface (model §3.1, Appendix C).
type metaExpose struct {
	Device metaExposeDevice  `json:"device"`
	Fields []metaExposeField `json:"fields"`
}

type metaExposeDevice struct {
	Name         string `json:"name,omitempty"`
	Model        string `json:"model,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
}

type metaExposeField struct {
	Key      string       `json:"key"`
	Name     string       `json:"name"`
	Type     string       `json:"type"`
	Options  []string     `json:"options,omitempty"`
	Writable bool         `json:"writable,omitempty"`
	Command  *metaCommand `json:"command,omitempty"`
}

type metaCommand struct {
	Action    string `json:"action,omitempty"`
	ValueKey  string `json:"value_key,omitempty"`
	ValueType string `json:"value_type,omitempty"`
}

// SlotBridge owns one canonical power slot and publishes it to MQTT.
type SlotBridge struct {
	cfg Config
	pub sharedmqtt.Publisher
	log Logger

	mu     sync.RWMutex
	state  powerState
	last   powerState // last published snapshot (for change dedup)
	online bool       // bridge (this slot's client) connected; gates state publishing
	intent *bool      // last accepted set_power value; nil until a /cmd arrives
}

// New constructs a SlotBridge.
func New(cfg Config, pub sharedmqtt.Publisher, log Logger) *SlotBridge {
	return &SlotBridge{cfg: cfg, pub: pub, log: log}
}

// SetConnected marks whether this slot's paho client is connected. While
// disconnected, telemetry is not published (the LWT already shows /status
// offline). State from the Shelly arriving between connects is held and
// published on the next connect via PublishMeta+replay.
func (b *SlotBridge) SetConnected(connected bool) {
	b.mu.Lock()
	b.online = connected
	b.mu.Unlock()
}

// PublishMeta publishes the retained birth certificate. Called on (re)connect.
func (b *SlotBridge) PublishMeta() {
	p := metaPayload{
		Schema: "1.0",
		Role:   "power",
		Device: metaDevice{
			Model:  b.cfg.DeviceModel,
			Serial: b.cfg.DeviceSerial,
		},
		Link:     "wifi",
		Location: b.cfg.Location,
		Host:     b.cfg.Host,
		Capabilities: metaCapabilities{
			FailSafe: b.cfg.FailSafe,
			Feeds:    b.cfg.Feeds,
		},
		Expose: &metaExpose{
			Device: metaExposeDevice{
				Name:         b.cfg.DeviceModel,
				Model:        b.cfg.DeviceModel,
				Manufacturer: "Shelly",
			},
			Fields: []metaExposeField{
				{
					Key:      "power",
					Name:     "Power",
					Type:     "enum",
					Options:  []string{"on", "off"},
					Writable: true,
					Command:  &metaCommand{Action: "set_power", ValueKey: "value", ValueType: "string"},
				},
			},
		},
	}
	data, err := json.Marshal(p)
	if err != nil {
		b.log.Warnf("marshal meta: %v", err)
		return
	}
	_ = b.pub.Publish(b.metaTopic(), true, data)
}

// HandleTelemetry applies a Shelly native power observation ("on"|"off") and
// publishes the retained /state snapshot if it changed. device_online is set
// true: a native status announce means the Shelly is reachable. The native
// status announce IS the power observation, so this is the single entry point.
// apower is the announce's power draw in W (nil = the announce has none, the
// last reading stays); it is rounded to whole watts, so noise below 1 W does
// not republish /state.
func (b *SlotBridge) HandleTelemetry(power string, apower *float64) {
	if power != "on" && power != "off" {
		return
	}
	b.mu.Lock()
	st := b.state
	wasOffline := !st.DeviceOnline
	prevErr := st.Error
	prevPower := st.Power
	st.Power = power
	st.DeviceOnline = true
	st.Error = ""
	if apower != nil {
		st.apower, st.hasApower = math.Round(*apower), true
	}
	snap, changed := b.snapshotLocked(st)
	b.mu.Unlock()
	if changed {
		// Degraded → recovered transition (clears a MarkDeviceOffline error):
		// Warn per the logging convention §3 so the episode is greppable at
		// warning level alongside the offline transition. First-ever telemetry
		// (no prior error) is just normal operation → Info. A change of the
		// power draw alone is Debug: it changes often while a load runs.
		if wasOffline && prevErr != "" {
			b.log.Warnf("shelly reachable again: device_online=true (cleared: %s)", prevErr)
		}
		if wasOffline || prevPower != power {
			b.log.Infof("state published: power=%s device_online=true", st.Power)
		} else {
			b.log.Debugf("state published: power=%s apower=%.0f", st.Power, st.apower)
		}
		b.publishState(snap)
	}
}

// MarkDeviceOnline records that the Shelly is connected to the broker (its
// "<id>/online" = "true") WITHOUT touching power: that topic says nothing about
// the relay, and only "<id>/status/switch:0" may set it.
func (b *SlotBridge) MarkDeviceOnline() {
	b.mu.Lock()
	st := b.state
	wasOffline := !st.DeviceOnline
	prevErr := st.Error
	st.DeviceOnline = true
	st.Error = ""
	snap, changed := b.snapshotLocked(st)
	b.mu.Unlock()
	if changed {
		if wasOffline && prevErr != "" {
			b.log.Warnf("shelly reachable again: device_online=true (cleared: %s)", prevErr)
		}
		b.log.Infof("state published: power=%s device_online=true", st.Power)
		b.publishState(snap)
	}
}

// MarkDeviceOffline sets the Shelly unreachable (no native announce within the
// staleness window) and publishes a snapshot. Called by the staleness watcher.
func (b *SlotBridge) MarkDeviceOffline(reason string) {
	b.mu.Lock()
	st := b.state
	st.DeviceOnline = false
	st.Error = reason
	st.apower, st.hasApower = 0, false // a stale draw must not read as live
	snap, changed := b.snapshotLocked(st)
	b.mu.Unlock()
	if changed {
		// device_online=false is the degraded transition — Warn per the logging
		// convention §3 (change-dedup keeps repeat watcher ticks silent).
		b.log.Warnf("device offline: %s", reason)
		b.publishState(snap)
	}
}

// HandleCommand parses a /cmd JSON payload and dispatches it to the Commander.
// /cmd is retained (self-healing steady-state, model §8); on reconnect the
// broker replays the last command and the bridge re-applies it.
func (b *SlotBridge) HandleCommand(payload []byte) {
	var c schema.CmdPayload
	if err := json.Unmarshal(payload, &c); err != nil {
		b.log.Warnf("cmd: parse: %v", err)
		return
	}
	if b.cfg.Commander == nil {
		b.log.Warnf("cmd: no commander configured")
		return
	}
	switch c.Action {
	case "set_power":
		var on bool
		switch c.Value {
		case "on":
			on = true
		case "off":
			on = false
		default:
			b.log.Warnf("cmd set_power: unknown value %q (want on|off)", c.Value)
			return
		}
		b.mu.Lock()
		b.intent = &on
		b.mu.Unlock()
		if err := b.cfg.Commander.SetPower(on); err != nil {
			b.log.Warnf("cmd set_power: %v", err)
		}
	default:
		b.log.Warnf("cmd: unknown action %q", c.Action)
	}
}

// ReassertIntent re-sends the last /cmd set_power intent to the Shelly. Call
// it when the Shelly (re)connects to the broker. The replay of the retained
// /cmd on the bridge's own reconnect covers only half of the outage case: the
// Shelly RPC is not retained, so after a site power cut the bridge can replay
// the intent before the Shelly is on the broker. The command is then lost, and
// the relay stays in its power-on default (2026-10-22: antenna power stayed on
// although the intent was off). No-op until a /cmd has arrived.
func (b *SlotBridge) ReassertIntent() {
	b.mu.RLock()
	intent := b.intent
	b.mu.RUnlock()
	if intent == nil || b.cfg.Commander == nil {
		return
	}
	b.log.Infof("shelly reconnected: re-applying set_power %s", onOff(*intent))
	if err := b.cfg.Commander.SetPower(*intent); err != nil {
		b.log.Warnf("re-apply set_power: %v", err)
	}
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// snapshotLocked stores the candidate state, dedups against last, and returns
// the snapshot plus whether it changed. Caller holds mu.
func (b *SlotBridge) snapshotLocked(st powerState) (powerState, bool) {
	if !b.online {
		// Not connected: hold state, do not publish (LWT covers liveness).
		b.state = st
		return st, false
	}
	changed := st != b.last
	if changed {
		b.state = st
		b.last = st
	}
	return st, changed
}

// publishState marshals the snapshot with an RFC3339 ts and publishes it
// retained to /state.
func (b *SlotBridge) publishState(st powerState) {
	p := stateEnvelope{TS: time.Now().UTC().Format(time.RFC3339)}
	p.powerState = st
	if st.hasApower {
		w := st.apower
		p.Apower = &w
	}
	data, err := json.Marshal(p)
	if err != nil {
		b.log.Warnf("marshal state: %v", err)
		return
	}
	_ = b.pub.Publish(b.stateTopic(), true, data)
}

// stateEnvelope is the published /state shape: an RFC3339 ts plus the canonical
// power state fields (embedded).
type stateEnvelope struct {
	TS         string `json:"ts"`
	powerState        // embedded → top-level fields
	// Apower is the active power draw in whole watts (Gen2+ plugs). Absent
	// for a Gen1 plug, before the first reading and while device_online is
	// false; 0 is a real reading.
	Apower *float64 `json:"apower,omitempty"`
}

// ------------------------------------------------------------------
// Topic helpers
// ------------------------------------------------------------------

func (b *SlotBridge) metaTopic() string {
	return schema.MetaTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot)
}
func (b *SlotBridge) stateTopic() string {
	return schema.StateTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot)
}

// CmdTopic returns the /cmd topic (exported for main to subscribe).
func (b *SlotBridge) CmdTopic() string { return schema.CmdTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot) }
