// Package bridge owns the canonical tuner state model and translates the
// Tuner Genius XL state (internal/tgxl.State) into MQTT publishes following the
// station integration model (slot muehle/hf/tuner). It also dispatches /cmd
// intent (set_inline, set_operate, set_antenna, tune) via a Commander.
package bridge

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"tgxl-tuner-bridge/internal/tgxl"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"
)

// Commander is the tuner control surface the bridge drives from /cmd.
type Commander = tgxl.Commander

// Config is the subset of config the bridge needs.
type Config struct {
	Site, Station, Slot string
	Location            string // physical location label, e.g. "bauwagen"
	Host                string // compute node, published in /meta

	DeviceModel string
	DeviceLink  string

	Commander Commander // may be nil (read-only)

	// PASlot is the PA slot whose /state gates `tune` (default "pa"). The
	// bridge refuses to tune unless that state shows the PA is not in operate.
	PASlot string
}

// Logger is the minimal logging surface the bridge uses.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
	Debugf(format string, args ...any)
}

// Bridge owns the canonical tuner state and publishes it to MQTT.
type Bridge struct {
	cfg Config
	pub sharedmqtt.Publisher
	log Logger

	mu       sync.RWMutex
	state    tgxl.State
	last     tgxl.State
	hasLast  bool // RepublishState is a no-op until a snapshot has published
	serial   string
	firmware string

	tuneRefused  string // why the last tune was refused; shown in /state for refusedFor
	refusedTimer *time.Timer
	pa           paState // last PA /state seen; zero value = nothing seen yet
	paStatus     string  // last PA bridge /status payload ("online"); "" = not seen
}

// paState is the part of the acom1200s-pa-bridge /state that gates tune.
type paState struct {
	seen   bool
	mode   string // "operate" | "standby"
	raw    string // pa_state: raw firmware mode (STANDBY, OPR/RX, OFF, UNKNOWN, ...); "" = not sent
	online bool   // device_online: false = amp off or silent
}

// paGate says whether a tune may start. It fails closed: no PA state seen
// yet, or a PA bridge whose /status is not "online" (its retained /state is
// then stale), means refuse. A PA that is offline (switched off or silent)
// cannot amplify, so that allows the tune (a deliberate trade-off, see
// CLAUDE.md HAZARD). While the PA is online, only a raw mode of STANDBY or
// OFF passes: acom maps UNKNOWN, ATAC, MENU, SERVICE, ... to "standby" too.
func paGate(p paState, status string) (ok bool, why string) {
	switch {
	case status == "":
		return false, "PA bridge status unknown"
	case status != "online":
		return false, "PA bridge offline"
	case !p.seen:
		return false, "PA state unknown"
	case !p.online:
		return true, ""
	case p.mode != "standby":
		return false, "PA is enabled"
	case p.raw != "" && p.raw != "STANDBY" && p.raw != "OFF":
		return false, "PA mode " + p.raw + " is not STANDBY"
	}
	return true, ""
}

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
	Model    string `json:"model"`
	Serial   string `json:"serial,omitempty"`
	Firmware string `json:"firmware,omitempty"`
}

// metaCapabilities is the §7.1 tuner capability contract.
type metaCapabilities struct {
	Inline    bool     `json:"inline"`
	TuneModes []string `json:"tune_modes"`
	Antennas  int      `json:"antennas"`
}

type metaExpose struct {
	Device  metaExposeDevice   `json:"device"`
	Fields  []metaExposeField  `json:"fields"`
	Actions []metaExposeAction `json:"actions,omitempty"`
}

type metaExposeDevice struct {
	Name         string `json:"name,omitempty"`
	Model        string `json:"model,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Area         string `json:"area,omitempty"`
}

type metaExposeField struct {
	Key        string       `json:"key"`
	Name       string       `json:"name"`
	Type       string       `json:"type"`
	Unit       string       `json:"unit,omitempty"`
	Class      string       `json:"class,omitempty"`
	StateClass string       `json:"state_class,omitempty"`
	Min        *float64     `json:"min,omitempty"`
	Max        *float64     `json:"max,omitempty"`
	Step       *float64     `json:"step,omitempty"`
	Options    []string     `json:"options,omitempty"`
	OptionsRef string       `json:"options_ref,omitempty"`
	Writable   bool         `json:"writable,omitempty"`
	Command    *metaCommand `json:"command,omitempty"`
}

type metaExposeAction struct {
	Key        string       `json:"key"`
	Name       string       `json:"name"`
	Options    []string     `json:"options,omitempty"`
	OptionsRef string       `json:"options_ref,omitempty"`
	Command    *metaCommand `json:"command"`
}

type metaCommand struct {
	Action    string `json:"action,omitempty"`
	ValueKey  string `json:"value_key,omitempty"`
	ValueType string `json:"value_type,omitempty"`
}

// cmdPayload: every action carries its argument under the conventional `value`.
type cmdPayload struct {
	Action string          `json:"action"`
	Value  json.RawMessage `json:"value,omitempty"`
}

// New constructs a Bridge.
func New(cfg Config, pub sharedmqtt.Publisher, log Logger) *Bridge {
	return &Bridge{cfg: cfg, pub: pub, log: log}
}

func fptr(v float64) *float64 { return &v }

// Meta builds the birth certificate (exported for tests).
func (b *Bridge) Meta() metaPayload {
	b.mu.RLock()
	serial, fw := b.serial, b.firmware
	b.mu.RUnlock()
	return metaPayload{
		Schema: "1.0",
		Role:   "tuner",
		Device: metaDevice{Model: b.cfg.DeviceModel, Serial: serial, Firmware: fw},
		Link:   b.cfg.DeviceLink, Location: b.cfg.Location, Host: b.cfg.Host,
		Capabilities: metaCapabilities{Inline: true, TuneModes: []string{"auto"}, Antennas: 3},
		Expose: &metaExpose{
			Device: metaExposeDevice{Name: "HF ATU", Model: b.cfg.DeviceModel, Manufacturer: "FlexRadio"},
			Fields: []metaExposeField{
				{Key: "swr", Name: "SWR", Type: "number", Unit: "ratio", Class: "swr", StateClass: "measurement"},
				{Key: "fwd", Name: "Forward Power", Type: "number", Unit: "W", Class: "power", StateClass: "measurement"},
				{Key: "inline", Name: "In Line", Type: "boolean", Writable: true,
					Command: &metaCommand{Action: "set_inline", ValueKey: "value", ValueType: "bool"}},
				{Key: "operate", Name: "Operate", Type: "boolean", Writable: true,
					Command: &metaCommand{Action: "set_operate", ValueKey: "value", ValueType: "bool"}},
				{Key: "antenna", Name: "Antenna", Type: "number", Writable: true,
					Min: fptr(1), Max: fptr(3), Step: fptr(1),
					Command: &metaCommand{Action: "set_antenna", ValueKey: "value", ValueType: "number"}},
				{Key: "settling", Name: "Tuning", Type: "boolean"},
				{Key: "ptt", Name: "PTT", Type: "boolean"},
				{Key: "fault", Name: "Fault", Type: "string"},
				{Key: "message", Name: "Message", Type: "string"},
				{Key: "tune_refused", Name: "Tune Refused", Type: "string"},
				{Key: "device_online", Name: "Device Online", Type: "boolean"},
			},
			Actions: []metaExposeAction{
				{Key: "tune", Name: "Tune", OptionsRef: "tune_modes",
					Command: &metaCommand{Action: "tune", ValueKey: "value", ValueType: "enum"}},
			},
		},
	}
}

// PublishMeta publishes the retained birth certificate. Called on (re)connect.
func (b *Bridge) PublishMeta() {
	data, err := json.Marshal(b.Meta())
	if err != nil {
		b.log.Errorf("marshal meta: %v", err)
		return
	}
	_ = b.pub.Publish(b.metaTopic(), true, data)
}

// SetDeviceInfo records serial/firmware from the TGXL `info` reply and
// republishes /meta when they changed.
func (b *Bridge) SetDeviceInfo(info tgxl.Info) {
	b.mu.Lock()
	changed := b.serial != info.Serial || b.firmware != info.Version
	b.serial, b.firmware = info.Serial, info.Version
	b.mu.Unlock()
	if changed {
		b.PublishMeta()
	}
}

// HandleTelemetry updates the cached state and publishes /state when a
// published field changed (change-dedup, model §8).
func (b *Bridge) HandleTelemetry(st tgxl.State) {
	b.mu.Lock()
	b.state = st
	changed := st != b.last
	if changed {
		b.last = st
		b.hasLast = true
	}
	b.mu.Unlock()
	if changed {
		b.publishState(st)
	}
}

// SetDeviceOnline updates device_online/error; /status (bridge LWT) is unaffected.
func (b *Bridge) SetDeviceOnline(online bool, errMsg string) {
	b.mu.Lock()
	b.state.DeviceOnline = online
	b.state.Error = errMsg
	if !online {
		b.state.Settling = false
	}
	snap := b.state
	changed := snap != b.last
	if changed {
		b.last = snap
		b.hasLast = true
	}
	b.mu.Unlock()
	if changed {
		b.publishState(snap)
	}
}

// RepublishState re-lands the retained /state after an MQTT (re)connect. No-op
// until the first snapshot has published (never an all-zero snapshot).
func (b *Bridge) RepublishState() {
	b.mu.Lock()
	if !b.hasLast {
		b.mu.Unlock()
		return
	}
	snap := b.state
	b.mu.Unlock()
	b.publishState(snap)
}

// PATopic returns the PA /state topic the bridge subscribes to for the tune gate.
func (b *Bridge) PATopic() string {
	slot := b.cfg.PASlot
	if slot == "" {
		slot = "pa"
	}
	return schema.SiblingTopic(b.cfg.Site, b.cfg.Station, slot, "state")
}

// PAStatusTopic returns the PA bridge /status (LWT) topic. The tune gate
// trusts the PA /state only while this reads "online".
func (b *Bridge) PAStatusTopic() string {
	slot := b.cfg.PASlot
	if slot == "" {
		slot = "pa"
	}
	return schema.StatusTopic(b.cfg.Site, b.cfg.Station, slot)
}

// HandlePAStatus records the PA bridge /status (retained LWT). An empty
// payload clears it: the gate then refuses.
func (b *Bridge) HandlePAStatus(payload []byte) {
	b.mu.Lock()
	b.paStatus = strings.TrimSpace(string(payload))
	ok, _ := paGate(b.pa, b.paStatus)
	b.mu.Unlock()
	if ok {
		b.clearTuneRefused()
	}
}

// HandlePAState records the PA /state (retained, so it arrives on subscribe).
// An empty or unparsable payload clears the knowledge: the gate then refuses.
func (b *Bridge) HandlePAState(payload []byte) {
	var v struct {
		Mode   string `json:"mode"`
		Raw    string `json:"pa_state"`
		Online *bool  `json:"device_online"`
	}
	st := paState{}
	if err := json.Unmarshal(payload, &v); err != nil {
		if len(payload) > 0 {
			b.log.Warnf("pa state: parse: %v", err)
		}
	} else if v.Mode != "" {
		st = paState{seen: true, mode: v.Mode, raw: v.Raw, online: v.Online == nil || *v.Online}
	}
	b.mu.Lock()
	b.pa = st
	ok, _ := paGate(st, b.paStatus)
	b.mu.Unlock()
	if ok {
		b.clearTuneRefused() // the cause is gone
	}
}

// HandleCommand parses a /cmd JSON payload and dispatches it.
func (b *Bridge) HandleCommand(payload []byte) {
	var c cmdPayload
	if err := json.Unmarshal(payload, &c); err != nil {
		b.log.Warnf("cmd: parse: %v", err)
		return
	}
	if b.cfg.Commander == nil {
		b.log.Warnf("cmd: no commander configured")
		return
	}
	if len(c.Value) == 0 {
		b.log.Warnf("cmd %s: missing value", c.Action)
		return
	}
	switch c.Action {
	case "set_inline", "set_operate":
		var v bool
		if err := json.Unmarshal(c.Value, &v); err != nil {
			b.log.Warnf("cmd %s: bad value: %v", c.Action, err)
			return
		}
		var err error
		if c.Action == "set_inline" {
			err = b.cfg.Commander.SetInline(v)
		} else {
			err = b.cfg.Commander.SetOperate(v)
		}
		if err != nil {
			b.log.Warnf("cmd %s: %v", c.Action, err)
		}
	case "set_antenna":
		var n int
		if err := json.Unmarshal(c.Value, &n); err != nil || n < 1 || n > 3 {
			b.log.Warnf("cmd set_antenna: bad value %s (want 1..3)", string(c.Value))
			return
		}
		if err := b.cfg.Commander.SetAntenna(n); err != nil {
			b.log.Warnf("cmd set_antenna: %v", err)
		}
	case "tune":
		var mode string
		if err := json.Unmarshal(c.Value, &mode); err != nil {
			b.log.Warnf("cmd tune: bad value: %v", err)
			return
		}
		switch strings.ToLower(mode) {
		case "auto":
		case "mem", "full":
			// ATR-1000 legacy modes: the TGXL recalls memory solutions by itself.
			b.log.Debugf("cmd tune: legacy mode %q treated as auto", mode)
		default:
			b.log.Warnf("cmd tune: unknown mode %q", mode)
			return
		}
		b.mu.RLock()
		ok, why := paGate(b.pa, b.paStatus)
		b.mu.RUnlock()
		if ok {
			b.clearTuneRefused()
		} else {
			b.log.Warnf("cmd tune refused: %s", why)
			b.refuseTune(why)
			return
		}
		if err := b.cfg.Commander.Tune(); err != nil {
			b.log.Warnf("cmd tune: %v", err)
		}
	default:
		b.log.Warnf("cmd: unknown action %q", c.Action)
	}
}

// refusedFor is how long /state carries tune_refused after a refused tune.
const refusedFor = 10 * time.Second

type stateEnvelope struct {
	TS string `json:"ts"`
	tgxl.State
	// TuneRefused is set for refusedFor after a tune was refused (PA enabled
	// or unknown), so consoles can show why nothing happened. Absent otherwise.
	TuneRefused string `json:"tune_refused,omitempty"`
}

// refuseTune raises tune_refused in /state and clears it after refusedFor.
func (b *Bridge) refuseTune(why string) {
	b.mu.Lock()
	b.tuneRefused = why
	if b.refusedTimer != nil {
		b.refusedTimer.Stop()
	}
	b.refusedTimer = time.AfterFunc(refusedFor, b.clearTuneRefused)
	snap := b.state
	b.mu.Unlock()
	b.publishState(snap)
}

func (b *Bridge) clearTuneRefused() {
	b.mu.Lock()
	if b.tuneRefused == "" {
		b.mu.Unlock()
		return
	}
	b.tuneRefused = ""
	if b.refusedTimer != nil {
		b.refusedTimer.Stop()
		b.refusedTimer = nil
	}
	snap := b.state
	b.mu.Unlock()
	b.publishState(snap)
}

func (b *Bridge) publishState(st tgxl.State) {
	b.mu.RLock()
	refused := b.tuneRefused
	b.mu.RUnlock()
	data, err := json.Marshal(stateEnvelope{TS: time.Now().UTC().Format(time.RFC3339), State: st, TuneRefused: refused})
	if err != nil {
		b.log.Errorf("marshal state: %v", err)
		return
	}
	_ = b.pub.Publish(b.stateTopic(), true, data)
}

func (b *Bridge) metaTopic() string  { return schema.MetaTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot) }
func (b *Bridge) stateTopic() string { return schema.StateTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot) }

// CmdTopic returns the /cmd topic (exported for main to subscribe).
func (b *Bridge) CmdTopic() string { return schema.CmdTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot) }
