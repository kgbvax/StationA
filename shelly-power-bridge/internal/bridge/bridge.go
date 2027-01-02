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

	// Outside-change adoption (docs/shelly-power-bridge-mqtt-api.md §6.1).
	// lastCmdAt is when the bridge last sent a command that moves the relay;
	// reconnectAt is when the Shelly last connected live; connectedAt is when
	// this slot's MQTT client last connected. pending is an outside change
	// waiting for its confirmation delay; rewrite is an adopted intent whose
	// retained /cmd publish has not succeeded yet. mismatchSince and
	// mismatchWarned track a relay that stays away from the intent.
	lastCmdAt    time.Time
	reconnectAt  time.Time
	connectedAt  time.Time
	pending      *pendingAdopt
	rewrite      *bool
	rewriteRetry time.Time // earliest next publish of rewrite after a failure
	// lastPub is the last rewrite the bridge tried to publish, and echoes
	// counts the copies of each value (index 1 = on) that can still come back
	// on /cmd. A publish that timed out counts too: paho keeps the QoS 1
	// message and can deliver it late, after a reconnect.
	lastPub        *bool
	echoes         [2]int
	publishedAt    time.Time // when the last publish attempt returned
	lastFailAt     time.Time // when a publish attempt last timed out
	mismatchSince  time.Time
	mismatchWarned bool
	now            func() time.Time // time.Now; tests replace it
}

// pendingAdopt is an outside relay change that Tick adopts after adoptConfirm,
// unless a Shelly reconnect, an outage, a bridge reconnect, a command or a
// change back cancels it first.
type pendingAdopt struct {
	on bool
	at time.Time
}

// The adoption windows. adoptAfterCmd covers the status announces of a
// command in flight (two quick commands can announce out of step with the
// intent). adoptAfterReconnect covers a Shelly that rebooted (its first status
// carries the power-on default until ReassertIntent lands) and the bridge's
// own MQTT reconnect (queued announces and the retained /cmd replay arrive in
// either order). adoptConfirm is the delay before a change is adopted: a
// rebooted Shelly can announce its status before its online=true, and the
// reconnect then cancels the pending change. mismatchWarnAfter is how long
// the relay may stay away from the intent before Tick warns.
const (
	adoptAfterCmd       = 10 * time.Second
	adoptAfterReconnect = 30 * time.Second
	adoptConfirm        = 5 * time.Second
	mismatchWarnAfter   = 2 * time.Minute
	// rewriteRetryAfter spaces the retries of a failed /cmd rewrite: a publish
	// that times out blocks the jobs worker for the PUBACK wait, so a stalled
	// broker must not block it on every tick.
	rewriteRetryAfter = 30 * time.Second
	// echoWait is how long a published rewrite waits for its echo. The echo
	// and the broker's replay on a new subscription normally arrive within
	// milliseconds; a short wait keeps a lost echo from hiding a live command
	// of the same value.
	echoWait = 10 * time.Second
	// lateCopyWait is how long the bridge keeps counting a publish that
	// timed out. On a connection that stays up, the broker can still store
	// and echo it after a stall; a stall that lasts longer ends in a
	// keepalive reconnect, where paho resends it right after the connect.
	lateCopyWait = 2 * time.Minute
)

// New constructs a SlotBridge.
func New(cfg Config, pub sharedmqtt.Publisher, log Logger) *SlotBridge {
	return &SlotBridge{cfg: cfg, pub: pub, log: log, now: time.Now}
}

// SetConnected marks whether this slot's paho client is connected. While
// disconnected, telemetry is not published (the LWT already shows /status
// offline). State from the Shelly arriving between connects is held and
// published on the next connect via PublishMeta+replay.
func (b *SlotBridge) SetConnected(connected bool) {
	b.mu.Lock()
	b.online = connected
	if connected {
		b.connectedAt = b.now()
		b.pending = nil
	}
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
	b.noteOutsideChangeLocked(prevPower, power, wasOffline)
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

// noteOutsideChangeLocked records a relay change that may be an outside change
// (the plug button, the Shelly app, or Home Assistant talking to the plug
// directly) as pending; Tick adopts it after adoptConfirm. Only a change
// between two known positions on a live Shelly counts, outside the windows
// after the bridge's own command, a Shelly reconnect and the bridge's own MQTT
// reconnect, and only when the intent differs (or was never set). A change
// back before the confirmation cancels the pending change. Caller holds mu.
func (b *SlotBridge) noteOutsideChangeLocked(prevPower, power string, wasOffline bool) {
	on := power == "on"
	if b.pending != nil && b.pending.on != on {
		b.pending = nil
	}
	if b.cfg.Commander == nil || !b.online || wasOffline {
		return
	}
	if (prevPower != "on" && prevPower != "off") || prevPower == power {
		return
	}
	now := b.now()
	if now.Sub(b.lastCmdAt) < adoptAfterCmd || now.Sub(b.reconnectAt) < adoptAfterReconnect ||
		now.Sub(b.connectedAt) < adoptAfterReconnect {
		return
	}
	if b.intent != nil && *b.intent == on {
		return
	}
	b.pending = &pendingAdopt{on: on, at: now}
}

// Tick runs the delayed parts of the outside-change adoption. Call it
// periodically (every few seconds) on the slot's jobs worker. It adopts a
// pending change once adoptConfirm has passed, publishes the adopted intent as
// the retained /cmd (retrying a failed publish on the next tick), and warns
// once when the relay stays away from the intent for mismatchWarnAfter: the
// next replay of the retained /cmd would switch it.
func (b *SlotBridge) Tick() {
	b.mu.Lock()
	now := b.now()
	if p := b.pending; p != nil && now.Sub(p.at) >= adoptConfirm {
		b.pending = nil
		if b.state.DeviceOnline && b.state.Power == onOff(p.on) && (b.intent == nil || *b.intent != p.on) {
			on := p.on
			b.intent = &on
			b.rewrite = &on
			b.log.Infof("relay switched %s outside the bus: adopting it as the intent", onOff(on))
		}
	}
	// Stop waiting for echoes once no rewrite is outstanding and echoWait has
	// passed since the last attempt and since the bridge's own connect (paho
	// resends stored messages right after a reconnect). An echo can be lost:
	// /cmd is subscribed at QoS 0.
	if b.lastPub != nil && b.rewrite == nil && b.online && now.Sub(b.publishedAt) >= echoWait &&
		now.Sub(b.connectedAt) >= echoWait && now.Sub(b.lastFailAt) >= lateCopyWait {
		b.lastPub, b.echoes = nil, [2]int{}
	}
	rewrite := b.rewrite
	online := b.online
	// Hold the rewrite back while the relay is not in the adopted position
	// (a second press, or a Shelly reboot before ReassertIntent lands). The
	// rewrite is kept: a confirmed newer change replaces it, and otherwise it
	// goes out once the relay is back. The mismatch warning covers a relay
	// that stays away.
	relayAway := rewrite != nil && b.state.Power != onOff(*rewrite)
	retryLater := now.Before(b.rewriteRetry)
	warn := b.mismatchLocked(now)
	b.mu.Unlock()

	if warn != "" {
		b.log.Warnf("%s", warn)
	}
	if rewrite == nil || !online || retryLater || relayAway {
		return
	}
	data, _ := json.Marshal(schema.CmdPayload{Action: "set_power", Value: onOff(*rewrite)})
	b.mu.Lock()
	v := *rewrite
	b.lastPub = &v
	b.echoes[idx(v)]++
	b.publishedAt = now
	b.mu.Unlock()
	err := b.pub.Publish(b.CmdTopic(), true, data)
	b.mu.Lock()
	b.publishedAt = b.now()
	b.mu.Unlock()
	if err != nil {
		b.mu.Lock()
		b.lastFailAt = b.now()
		b.rewriteRetry = b.now().Add(rewriteRetryAfter)
		b.mu.Unlock()
		b.log.Warnf("update retained /cmd to %s (retry in %s): %v", onOff(*rewrite), rewriteRetryAfter, err)
		return
	}
	b.mu.Lock()
	if b.rewrite == rewrite {
		b.rewrite = nil
	}
	b.mu.Unlock()
	b.log.Infof("retained /cmd updated to set_power %s", onOff(*rewrite))
}

// mismatchLocked tracks a relay that stays away from the intent outside every
// window and returns a warning the first time it has lasted mismatchWarnAfter.
// It never adopts: a lost ReassertIntent looks the same. Caller holds mu.
func (b *SlotBridge) mismatchLocked(now time.Time) string {
	st := b.state
	mismatch := b.intent != nil && st.DeviceOnline && (st.Power == "on" || st.Power == "off") &&
		st.Power != onOff(*b.intent) && b.pending == nil &&
		now.Sub(b.lastCmdAt) >= adoptAfterCmd && now.Sub(b.reconnectAt) >= adoptAfterReconnect
	if !mismatch {
		b.mismatchSince, b.mismatchWarned = time.Time{}, false
		return ""
	}
	if b.mismatchSince.IsZero() {
		b.mismatchSince = now
	}
	if b.mismatchWarned || now.Sub(b.mismatchSince) < mismatchWarnAfter {
		return ""
	}
	b.mismatchWarned = true
	return "relay is " + st.Power + " but the intent (retained /cmd) is " + onOff(*b.intent) +
		": the next replay of /cmd would switch it"
}

// MarkDeviceOnline records that the Shelly is connected to the broker (its
// "<id>/online" = "true") WITHOUT touching power: that topic says nothing about
// the relay, and only "<id>/status/switch:0" may set it.
func (b *SlotBridge) MarkDeviceOnline() {
	b.mu.Lock()
	b.pending = nil // a Shelly (re)connect: the pending change may be a reboot default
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
	b.pending = nil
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
// broker replays the last command and the bridge re-applies it. retained is
// the MQTT retain flag of the delivery: true only for the broker's replay on
// a new subscription, false for every live publish (MQTT 3.1.1).
func (b *SlotBridge) HandleCommand(payload []byte, retained bool) {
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
		// A replay that differs from an adopted change whose rewrite is not on
		// the broker yet is older than that change: the replayed value was
		// retained before the relay moved. Keep the relay, and let Tick publish
		// the rewrite. A live command always wins.
		// The same holds while a published rewrite waits for its echo: the
		// broker can replay the old value to a new subscription before it
		// stores the rewrite.
		if retained && b.rewrite != nil && *b.rewrite != on {
			keep := *b.rewrite
			b.rewriteRetry = time.Time{}
			b.mu.Unlock()
			b.log.Infof("cmd set_power %s: replay older than the adopted %s, keeping the relay", c.Value, onOff(keep))
			return
		}
		if retained && b.lastPub != nil && *b.lastPub != on && b.intent != nil && *b.intent == *b.lastPub {
			keep := *b.lastPub
			// Publish it again: if this replay is a newer command from another
			// client rather than the old value, the broker would otherwise keep
			// it while the relay stays at the adopted position.
			b.rewrite = &keep
			b.rewriteRetry = time.Time{}
			b.mu.Unlock()
			b.log.Infof("cmd set_power %s: replay older than the published %s, keeping the relay", c.Value, onOff(keep))
			return
		}
		// The echo of the bridge's own rewrite is not a command: the relay
		// was in that position when the bridge adopted it. Applying it would
		// undo a second press made since then, and would cancel its pending
		// change.
		if b.echoes[idx(on)] > 0 {
			// Only a live delivery is a copy of one attempt. A retained replay
			// is the broker's stored value and must not use up the count of
			// an attempt that paho still holds.
			if !retained {
				b.echoes[idx(on)]--
			}
			switch {
			case b.intent != nil && *b.intent != on:
				// A late copy of an older attempt: the broker now retains a
				// value the intent has moved on from. Publish the intent again.
				v := *b.intent
				b.rewrite = &v
				b.rewriteRetry = time.Time{}
			case b.rewrite != nil && *b.rewrite == on:
				b.rewrite = nil // a late copy of a timed-out attempt: the broker has it
			}
			b.mu.Unlock()
			return
		}
		// A live command with the value of an adopted change that is not on
		// the broker yet: the broker may not retain it (testui publishes
		// non-retained), so the rewrite must still go out.
		armRewrite := !retained && ((b.pending != nil && b.pending.on == on) || (b.rewrite != nil && *b.rewrite == on))
		b.intent = &on
		b.pending = nil
		b.rewrite = nil // a command from the bus is newer than an adopted change
		b.rewriteRetry = time.Time{}
		if armRewrite {
			v := on
			b.rewrite = &v
		}
		// Only a command that moves the relay opens the command window. A no-op
		// (the echo of the bridge's own /cmd rewrite, or a replay that matches)
		// causes no announce, and a window would hide the next outside change.
		if b.state.Power != c.Value {
			b.lastCmdAt = b.now()
		}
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
// although the intent was off). It also starts the reconnect quiet window, so
// the power-on default in the Shelly's first status is not adopted as an
// outside change. Sends nothing until a /cmd has arrived.
func (b *SlotBridge) ReassertIntent() {
	b.mu.Lock()
	now := b.now()
	b.reconnectAt = now
	b.pending = nil
	intent := b.intent
	if intent != nil {
		b.lastCmdAt = now
	}
	b.mu.Unlock()
	if intent == nil || b.cfg.Commander == nil {
		return
	}
	b.log.Infof("shelly reconnected: re-applying set_power %s", onOff(*intent))
	if err := b.cfg.Commander.SetPower(*intent); err != nil {
		b.log.Warnf("re-apply set_power: %v", err)
	}
}

func idx(on bool) int {
	if on {
		return 1
	}
	return 0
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
	// b.state always takes the new snapshot: a job that ran while the client
	// was disconnected can leave b.state apart from b.last, and a later
	// announce equal to b.last must still correct it. Only the publish is
	// deduplicated.
	b.state = st
	changed := st != b.last
	if changed {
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
