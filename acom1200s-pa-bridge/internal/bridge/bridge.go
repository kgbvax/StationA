// Package bridge owns the canonical PA state model and translates decoded
// ACOM telemetry (internal/acom.Observation) into MQTT publishes following the
// station integration model (slot muehle/hf/pa). It also dispatches /cmd
// intent to the amplifier via a Commander.
package bridge

import (
	"encoding/json"
	"math"
	"sync"
	"time"

	"acom1200s-pa-bridge/internal/acom"
	"acom1200s-pa-bridge/internal/ha"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"
)

// Commander is the amplifier control surface the bridge drives from /cmd. The
// device (internal/acom.Device) implements it; tests use a fake.
//
// Power is deliberately absent: the bridge is a pure observer of the amp's
// power state (pa.power, read from telemetry). Powering the PA on/off is owned
// by the power-distribution layer (the hf/switch slot's remote-on relays).
type Commander interface {
	SetMode(mode string) error // "operate" | "standby"
	SetBand(band string) error // canonical band label, e.g. "20m"
}

// Config is the subset of config the bridge needs.
type Config struct {
	Site               string // e.g. "muehle"
	Station            string // e.g. "hf"
	Slot               string // e.g. "pa"
	Location           string // physical location label, e.g. "bauwagen"
	Host               string // compute node, published in /meta
	DiscoveryPrefix    string // e.g. "homeassistant"
	AvailTopic         string // <site>/<station>/<slot>/status (LWT topic)
	PublishHADiscovery bool   // gate legacy embedded HA discovery (model §9); default false

	// Device identity for /meta. The ACOM protocol reports no serial, so
	// DeviceSerial is a stable configured identifier (defaulted when empty).
	DeviceModel  string
	DeviceSerial string
	DeviceLink   string

	// Commander executes /cmd intent. May be nil (read-only deploy).
	Commander Commander
}

// Logger is the minimal logging surface the bridge uses.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
	Debugf(format string, args ...any)
}

// Bridge owns the canonical PA state and publishes it to MQTT.
type Bridge struct {
	cfg Config
	pub sharedmqtt.Publisher
	log Logger
	dev ha.Device

	mu    sync.RWMutex
	state paState
	disco bool

	// Deduplication state. The amp sends telemetry frames at a high rate even in
	// OPR/RX with no meaningful change. We publish every frame while keyed or in
	// an error condition (so power/SWR meters and fault evolution are live) and
	// whenever a non-noise field changes, but throttle identical idle RX snapshots
	// to a heartbeat interval.
	lastPub      paState
	lastPubAt    time.Time
	lastPubTopic string
}

// idleHeartbeat is the maximum time between retained /state publishes when the
// PA is idle (keyed=rx, no fault, no error, online). Keeps subscribers confident
// the slot is alive without flooding the bus.
const idleHeartbeat = 60 * time.Second

// paState is the canonical PA state (integration model §7.1) plus the raw
// diagnostic pa_state and the optional device_online/error fields (§3).
type paState struct {
	Mode         string  `json:"mode"` // operate | standby | bypass
	Band         string  `json:"band,omitempty"`
	Keyed        string  `json:"keyed"` // rx | tx | inhibited
	FwdPowerW    uint16  `json:"fwd_power_w"`
	RflPowerW    uint16  `json:"rfl_power_w"`
	TempC        float64 `json:"temp_c"`
	SWR          float64 `json:"swr"`
	Fault        string  `json:"fault"`    // none | swr | temp | reflected | other
	PaState      string  `json:"pa_state"` // raw firmware mode (diagnostic)
	Power        string  `json:"power"`    // on | off (actual, from telemetry)
	DeviceOnline bool    `json:"device_online"`
	Error        string  `json:"error,omitempty"`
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
	Model    string `json:"model"`
	Serial   string `json:"serial"`
	Firmware string `json:"firmware,omitempty"`
}

// metaCapabilities is the §7.1 PA capability contract.
type metaCapabilities struct {
	Bands      []string `json:"bands"`
	MaxPowerW  int      `json:"max_power_w"`
	BandSource string   `json:"band_source"`
	RfSample   bool     `json:"rf_sample"`
	KeyInput   string   `json:"key_input"`
	AlcOut     bool     `json:"alc_out"`
	Modes      []string `json:"modes"`
}

// metaExpose is the consumer-neutral field surface (model §3.1, Appendix C).
// It carries NO consumer vocabulary; hadiscovery renders HA entities from it.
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

// metaExposeField describes one /state field. type is number|enum|boolean|string.
// options_ref names a capabilities key holding the enum options. writable + a
// command descriptor make it a setpoint; the consumer renders the command into
// its own /cmd syntax.
type metaExposeField struct {
	Key        string       `json:"key"`
	Name       string       `json:"name"`
	Type       string       `json:"type"`
	Unit       string       `json:"unit,omitempty"`
	Class      string       `json:"class,omitempty"`
	StateClass string       `json:"state_class,omitempty"`
	Options    []string     `json:"options,omitempty"`
	OptionsRef string       `json:"options_ref,omitempty"`
	Writable   bool         `json:"writable,omitempty"`
	Command    *metaCommand `json:"command,omitempty"`
	On         string       `json:"on,omitempty"`
	Off        string       `json:"off,omitempty"`
}

type metaExposeAction struct {
	Key     string       `json:"key"`
	Name    string       `json:"name"`
	Command *metaCommand `json:"command"`
}

// metaCommand describes how a write is encoded on /cmd (Appendix C).
type metaCommand struct {
	Action    string `json:"action,omitempty"`
	ValueKey  string `json:"value_key,omitempty"`
	ValueType string `json:"value_type,omitempty"`
}

// cmdPayload is the /cmd JSON the bridge accepts — the shared value-key
// convention (schema.CmdPayload): the argument rides under `value`.
type cmdPayload = schema.CmdPayload

// New constructs a Bridge.
func New(cfg Config, pub sharedmqtt.Publisher, log Logger) *Bridge {
	serial := cfg.DeviceSerial
	if serial == "" {
		serial = "acom-1200s"
	}
	return &Bridge{
		cfg: cfg,
		pub: pub,
		log: log,
		dev: ha.Device{Serial: serial, Model: cfg.DeviceModel, Name: cfg.DeviceModel},
	}
}

// PublishMeta publishes the retained birth certificate. Called on (re)connect.
func (b *Bridge) PublishMeta() {
	b.mu.RLock()
	loc := b.cfg.Location
	host := b.cfg.Host
	b.mu.RUnlock()

	p := metaPayload{
		Schema: "1.0",
		Role:   "pa",
		Device: metaDevice{
			Model:  b.cfg.DeviceModel,
			Serial: b.dev.Serial,
		},
		Link:     b.cfg.DeviceLink,
		Location: loc,
		Host:     host,
		Capabilities: metaCapabilities{
			Bands:      acom.BandOptions,
			MaxPowerW:  1200,
			BandSource: "rf_sense", // amp auto-bands by sensing the RF drive; no CAT band-data cable (serial adapter)
			RfSample:   false,
			KeyInput:   "hardware",
			AlcOut:     true,
			Modes:      []string{"operate", "standby"},
		},
		Expose: &metaExpose{
			Device: metaExposeDevice{
				Name:         b.cfg.DeviceModel,
				Model:        b.cfg.DeviceModel,
				Manufacturer: "ACOM",
				// No Area: hadiscovery supplies the deployment-wide default HA area
				// (config `area`, default "Bauwagen") for slots that do not name one
				// (integration model §9 — the bridge carries no HA/area knowledge).
				// `loc` is still published above as the bus-identity location (model §3).
			},
			Fields: []metaExposeField{
				{Key: "mode", Name: "Mode", Type: "enum", OptionsRef: "modes", Writable: true,
					Command: &metaCommand{Action: "set_mode", ValueKey: "value", ValueType: "string"}},
				{Key: "band", Name: "Band", Type: "enum", OptionsRef: "bands", Writable: true,
					Command: &metaCommand{Action: "set_band", ValueKey: "value", ValueType: "string"}},
				// power is read-only telemetry of the amp's actual power state
				// (CanonicalPower from the firmware mode). Powering the PA on/off is
				// owned by the power-distribution layer (hf/switch), not this slot.
				{Key: "power", Name: "Power", Type: "enum", Options: []string{"on", "off"}},
				{Key: "keyed", Name: "Keyed", Type: "enum", Options: []string{"rx", "tx", "inhibited"}},
				{Key: "fwd_power_w", Name: "Forward Power", Type: "number", Unit: "W", Class: "power", StateClass: "measurement"},
				{Key: "rfl_power_w", Name: "Reflected Power", Type: "number", Unit: "W", Class: "power", StateClass: "measurement"},
				{Key: "temp_c", Name: "Temperature", Type: "number", Unit: "°C", Class: "temperature", StateClass: "measurement"},
				{Key: "swr", Name: "SWR", Type: "number", StateClass: "measurement"},
				{Key: "fault", Name: "Fault", Type: "enum", Options: []string{"none", "swr", "temp", "reflected", "other"}},
				{Key: "pa_state", Name: "PA State", Type: "string"},
				{Key: "device_online", Name: "Device Online", Type: "boolean"},
			},
		},
	}
	data, err := json.Marshal(p)
	if err != nil {
		b.log.Errorf("marshal meta: %v", err)
		return
	}
	_ = b.pub.Publish(b.metaTopic(), true, data)
}

// Reset clears runtime state on disconnect so stale values aren't carried over.
func (b *Bridge) Reset() {
	b.mu.Lock()
	b.state = paState{}
	b.disco = false
	b.lastPub = paState{}
	b.lastPubAt = time.Time{}
	b.mu.Unlock()
}

// HandleTelemetry canonicalizes a decoded frame, updates state, and publishes
// the retained /state snapshot only when something meaningful changed or the
// idle heartbeat elapsed. We keep the high telemetry rate while keyed=tx or in
// an error condition so power/SWR meters and fault evolution are live; in idle
// states (rx / inhibited) we dedupe identical snapshots to avoid bus flooding
// (model §8: retained state, not a firehose).
func (b *Bridge) HandleTelemetry(obs acom.Observation) {
	keyed := acom.CanonicalKeyed(obs.ModeRaw)
	fwd, rfl := obs.ForwardPower, obs.ReflectedPower
	// The amp's forward/reflected power telemetry is only meaningful while
	// keyed=tx. On the tx→rx transition the amp can keep reporting the last
	// transmit value (and the forward-power averager holds stale samples), which
	// leaves display units stuck at the last reported power. Zero the meters
	// whenever the amp is not keyed so consumers see 0 W in rx/inhibited.
	if keyed != "tx" {
		fwd, rfl = 0, 0
	}
	b.mu.Lock()
	b.state = paState{
		Mode:         acom.CanonicalMode(obs.ModeRaw),
		Band:         obs.BandName,
		Keyed:        keyed,
		FwdPowerW:    fwd,
		RflPowerW:    rfl,
		TempC:        roundTempC(obs.Temperature),
		SWR:          obs.SWR,
		Fault:        acom.CanonicalFault(obs.ErrByte, obs.ErrMsg),
		PaState:      obs.ModeRaw,
		Power:        acom.CanonicalPower(obs.ModeRaw),
		DeviceOnline: true,
		Error:        errMsgFor(obs.ErrByte, obs.ErrMsg),
	}
	snap := b.state
	shouldPublish := b.shouldPublishLocked(snap)
	if shouldPublish {
		b.lastPub = snap
		b.lastPubAt = time.Now()
	}
	b.mu.Unlock()
	if shouldPublish {
		b.publishState(snap)
	}
}

// shouldPublishLocked decides whether the given snapshot should be published.
// Caller must hold b.mu.
func (b *Bridge) shouldPublishLocked(snap paState) bool {
	// Highest-rate path: active transmission or any error condition (fault, error
	// message, offline). These are the states where consumers want live updates
	// for power meters, SWR, or fault evolution. Inhibited (standby) and RX are
	// idle states and should be throttled.
	if snap.Keyed == "tx" || b.isErrorCondition(snap) {
		return true
	}
	// Always publish when a non-noise field changes (mode, band, fault, power,
	// keyed state, device state, error). These are rare and consumers should see
	// them promptly.
	if b.lastPub.Mode != snap.Mode ||
		b.lastPub.Band != snap.Band ||
		b.lastPub.Keyed != snap.Keyed ||
		b.lastPub.Fault != snap.Fault ||
		b.lastPub.PaState != snap.PaState ||
		b.lastPub.Power != snap.Power ||
		b.lastPub.DeviceOnline != snap.DeviceOnline ||
		b.lastPub.Error != snap.Error {
		return true
	}
	// No significant change. Publish only on heartbeat so the broker retains a
	// fresh timestamp and subscribers know the slot is alive.
	return time.Since(b.lastPubAt) >= idleHeartbeat
}

// isErrorCondition reports whether the snapshot represents an error/fault state
// that should be published at the highest rate, even while keyed=rx.
func (b *Bridge) isErrorCondition(snap paState) bool {
	return snap.Fault != "none" || snap.Error != "" || !snap.DeviceOnline
}

// roundTempC rounds a Celsius temperature to 0.1 °C before publishing. The
// Kelvin→Celsius conversion (K − 273.15) accumulates float64 representation
// noise (e.g. 28.850000000000023); 0.1 °C is well within the amp's reported
// precision and keeps the bus payload clean.
func roundTempC(c float64) float64 { return math.Round(c*10) / 10 }

// SetDeviceOnline updates the device_online/error fields and publishes a
// snapshot. Called when the serial port is lost or regained; /status itself
// (the bridge LWT) is unaffected — the bridge is still up.
func (b *Bridge) SetDeviceOnline(online bool, errMsg string) {
	b.mu.Lock()
	b.state.DeviceOnline = online
	b.state.Error = errMsg
	// Losing the serial port means the amp is no longer reachable/powered from
	// the bus's point of view. Gaining it leaves Power for the next telemetry
	// frame to set from the actual firmware mode.
	if !online {
		b.state.Power = "off"
	}
	snap := b.state
	b.lastPub = paState{} // force the next publish after a reconnect/disconnect transition
	b.lastPubAt = time.Time{}
	b.mu.Unlock()
	b.publishState(snap)
}

// HandleCommand parses a /cmd JSON payload and dispatches it to the Commander.
// Unknown actions are logged and ignored.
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
	switch c.Action {
	case "set_mode":
		if err := b.cfg.Commander.SetMode(c.Value); err != nil {
			b.log.Warnf("cmd set_mode: %v", err)
		}
	case "set_band":
		if err := b.cfg.Commander.SetBand(c.Value); err != nil {
			b.log.Warnf("cmd set_band: %v", err)
		}
	default:
		// set_power is intentionally not handled here: the PA is a pure observer
		// of its power state; power-on/off is owned by the hf/switch slot.
		b.log.Warnf("cmd: unknown action %q", c.Action)
	}
}

// PublishDiscovery emits the legacy embedded HA discovery, gated behind
// cfg.PublishHADiscovery (model §9). Default off — discovery is rendered by
// the standalone hadiscovery consumer from /meta.expose. Safe to call
// repeatedly; only emits once per connect cycle.
func (b *Bridge) PublishDiscovery() {
	if !b.cfg.PublishHADiscovery {
		return
	}
	b.mu.Lock()
	if b.disco {
		b.mu.Unlock()
		return
	}
	b.disco = true
	dev := b.dev
	b.mu.Unlock()

	nodeID := ha.NodeID(dev.Serial)
	st := b.stateTopic()
	cmd := b.cmdTopic()
	avail := b.cfg.AvailTopic

	// Writable selects (mode, band) point at /cmd; telemetry sensors read /state.
	// The command_template wraps HA's selected option into the /cmd action JSON.
	selects := []struct {
		name, objectID, template, cmdTemplate string
		options                               []string
	}{
		{name: "Mode", objectID: "mode", template: "{{ value_json.mode }}",
			cmdTemplate: `{"action":"set_mode","value":"{{ value }}"}`,
			options:     []string{"operate", "standby"}},
		{name: "Band", objectID: "band", template: "{{ value_json.band }}",
			cmdTemplate: `{"action":"set_band","value":"{{ value }}"}`,
			options:     acom.BandOptions},
		// power is exposed as a read-only sensor below (the amp's actual power
		// state); it is not a writable select since the PA owns no power actuator.
	}
	for _, e := range selects {
		cfg, comp := ha.SelectEntity(e.name, e.objectID, st, cmd, e.template, e.cmdTemplate, e.options, dev, avail)
		topic := ha.ConfigTopic(b.cfg.DiscoveryPrefix, comp, nodeID, e.objectID)
		_ = publishDiscovery(b.pub, topic, cfg)
	}

	// Numeric/string telemetry sensors. HA sends the raw /cmd payload
	// "{{ value_json.<field> }}" extracts each field from the single state doc.
	sensors := []struct {
		name, objectID, unit, template string
	}{
		{name: "Forward Power", objectID: "fwd_power_w", unit: "W", template: "{{ value_json.fwd_power_w }}"},
		{name: "Reflected Power", objectID: "rfl_power_w", unit: "W", template: "{{ value_json.rfl_power_w }}"},
		{name: "Temperature", objectID: "temp_c", unit: "°C", template: "{{ value_json.temp_c }}"},
		{name: "SWR", objectID: "swr", unit: "", template: "{{ value_json.swr }}"},
		{name: "Keyed", objectID: "keyed", unit: "", template: "{{ value_json.keyed }}"},
		{name: "Fault", objectID: "fault", unit: "", template: "{{ value_json.fault }}"},
		{name: "Power", objectID: "power", unit: "", template: "{{ value_json.power }}"},
		{name: "PA State", objectID: "pa_state", unit: "", template: "{{ value_json.pa_state }}"},
	}
	for _, e := range sensors {
		cfg, comp := ha.SensorEntity(e.name, e.objectID, st, e.unit, e.template, dev, avail)
		topic := ha.ConfigTopic(b.cfg.DiscoveryPrefix, comp, nodeID, e.objectID)
		_ = publishDiscovery(b.pub, topic, cfg)
	}

	// device_online as a binary_sensor.
	onCfg, onComp := ha.BinaryEntity("Device Online", "device_online", st, "true", "false",
		"{{ value_json.device_online }}", dev, avail)
	_ = publishDiscovery(b.pub, ha.ConfigTopic(b.cfg.DiscoveryPrefix, onComp, nodeID, "device_online"), onCfg)
}

// publishState marshals the snapshot with an RFC3339 ts and publishes it
// retained to /state.
func (b *Bridge) publishState(st paState) {
	p := stateEnvelope{
		TS:      time.Now().UTC().Format(time.RFC3339),
		paState: st,
	}
	data, err := json.Marshal(p)
	if err != nil {
		b.log.Errorf("marshal state: %v", err)
		return
	}
	_ = b.pub.Publish(b.stateTopic(), true, data)
}

// stateEnvelope is the published /state shape: an RFC3339 ts plus the canonical
// PA state fields (embedded).
type stateEnvelope struct {
	TS string `json:"ts"`
	paState
}

// errMsgFor returns the human-readable fault string for /state.error, empty
// when there is no fault.
func errMsgFor(errByte byte, errMsg string) string {
	if errByte == 0xFF {
		return ""
	}
	return errMsg
}

// ------------------------------------------------------------------
// Topic helpers
// ------------------------------------------------------------------

func (b *Bridge) metaTopic() string {
	return schema.MetaTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot)
}
func (b *Bridge) stateTopic() string {
	return schema.StateTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot)
}
func (b *Bridge) cmdTopic() string {
	return schema.CmdTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot)
}

// CmdTopic returns the /cmd topic (exported for main to subscribe).
func (b *Bridge) CmdTopic() string { return b.cmdTopic() }
