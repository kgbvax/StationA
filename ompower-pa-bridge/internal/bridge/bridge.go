// Package bridge maps the OM Power amplifier status (internal/om.Status) onto
// the station PA slot contract (integration model §7.1, the same /meta and
// /state shape as acom1200s-pa-bridge, docs/pa-mqtt-api.md there) and
// dispatches /cmd intent.
package bridge

import (
	"encoding/json"
	"math"
	"sync"
	"time"

	"ompower-pa-bridge/internal/om"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"
)

// Commander is the amplifier control surface the bridge drives from /cmd.
// There is no power and no band control: power is owned by the station power
// layer, and the amplifier takes its band from the transceiver's CAT link.
type Commander interface {
	SetMode(mode string) error // "operate" | "standby"
	SetPower(power string) error
}

// Config is the subset of config the bridge needs.
type Config struct {
	Site, Station, Slot string
	Location, Host      string

	DeviceModel  string // configured model, replaced by the INFO reply
	DeviceSerial string
	DeviceLink   string
	MaxPowerW    int
	Bands        []string

	// ModeWritable advertises set_mode in /meta.expose ([control] allow_mode).
	ModeWritable bool
	// PowerWritable advertises set_power ([control] allow_power).
	PowerWritable bool
	Commander     Commander // may be nil (read-only)
}

// Logger is the minimal logging surface the bridge uses.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
	Debugf(format string, args ...any)
}

// Bridge owns the canonical PA state and publishes it.
type Bridge struct {
	cfg Config
	pub sharedmqtt.Publisher
	log Logger

	mu        sync.Mutex
	state     paState
	ident     identity // what /meta last published
	lastPub   paState
	lastPubAt time.Time
}

type identity struct{ model, serial, firmware string }

// idleHeartbeat is the longest gap between /state publishes while nothing
// changes and the PA is not transmitting.
const idleHeartbeat = 60 * time.Second

// paState is the canonical PA state (same fields as acom1200s-pa-bridge),
// plus warning (no ACOM equivalent; omitted when empty).
type paState struct {
	Mode         string  `json:"mode"`
	Band         string  `json:"band,omitempty"`
	Keyed        string  `json:"keyed"`
	FwdPowerW    int     `json:"fwd_power_w"`
	RflPowerW    int     `json:"rfl_power_w"`
	TempC        float64 `json:"temp_c"`
	SWR          float64 `json:"swr"`
	Fault        string  `json:"fault"`
	PaState      string  `json:"pa_state"`
	Power        string  `json:"power"`
	DeviceOnline bool    `json:"device_online"`
	Error        string  `json:"error,omitempty"`
	Warning      string  `json:"warning,omitempty"`
	WarmupS      int     `json:"warmup_s,omitempty"`   // seconds left, only while WARMUP
	CooldownS    int     `json:"cooldown_s,omitempty"` // seconds left, only while COOLDOWN
}

// New constructs a Bridge.
func New(cfg Config, pub sharedmqtt.Publisher, log Logger) *Bridge {
	if cfg.DeviceSerial == "" {
		cfg.DeviceSerial = "om-pa"
	}
	b := &Bridge{cfg: cfg, pub: pub, log: log}
	b.ident = identity{model: cfg.DeviceModel, serial: cfg.DeviceSerial}
	b.state = paState{Mode: "standby", Keyed: "inhibited", Fault: "none", PaState: "UNKNOWN", Power: "off"}
	return b
}

// PublishMeta publishes the retained birth certificate with the current
// identity.
func (b *Bridge) PublishMeta() {
	b.mu.Lock()
	id := b.ident
	b.mu.Unlock()
	data, err := json.Marshal(b.meta(id))
	if err != nil {
		b.log.Errorf("marshal meta: %v", err)
		return
	}
	_ = b.pub.Publish(schema.MetaTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot), true, data)
}

// HandleStatus maps an amplifier status to /state and publishes it when it
// changed, while transmitting, or on the idle heartbeat. A new INFO identity
// re-publishes /meta.
func (b *Bridge) HandleStatus(st om.Status) {
	snap := Canonical(st)
	b.mu.Lock()
	metaChanged := false
	if st.HasInfo {
		id := identity{model: st.Model, serial: st.Serial, firmware: st.Firmware}
		if id.model == "" {
			id.model = b.ident.model
		}
		if id != b.ident {
			b.ident, metaChanged = id, true
		}
	}
	b.state = snap
	publish := b.shouldPublishLocked(snap)
	if publish {
		b.lastPub, b.lastPubAt = snap, time.Now()
	}
	b.mu.Unlock()
	if metaChanged {
		b.PublishMeta()
	}
	if publish {
		b.publishState(snap)
	}
}

// SetDeviceOnline marks the amplifier link down (or up) and publishes.
func (b *Bridge) SetDeviceOnline(online bool, errMsg string) {
	b.mu.Lock()
	b.state.DeviceOnline = online
	b.state.Error = errMsg
	if !online {
		b.state.Power = "off"
		b.state.Keyed = "inhibited"
		b.state.FwdPowerW, b.state.RflPowerW, b.state.SWR = 0, 0, 0
	}
	snap := b.state
	b.lastPub, b.lastPubAt = paState{}, time.Time{}
	b.mu.Unlock()
	b.publishState(snap)
}

// HandleCommand parses a /cmd payload and dispatches it.
func (b *Bridge) HandleCommand(payload []byte) {
	var c schema.CmdPayload
	if err := json.Unmarshal(payload, &c); err != nil {
		b.log.Warnf("cmd: parse: %v", err)
		return
	}
	switch c.Action {
	case "set_mode":
		if b.cfg.Commander == nil {
			b.log.Warnf("cmd set_mode: no commander configured")
			return
		}
		if err := b.cfg.Commander.SetMode(c.Value); err != nil {
			b.log.Warnf("cmd set_mode %q: %v", c.Value, err)
		}
	case "set_power":
		if b.cfg.Commander == nil {
			b.log.Warnf("cmd set_power: no commander configured")
			return
		}
		b.log.Infof("cmd set_power %q", c.Value)
		if err := b.cfg.Commander.SetPower(c.Value); err != nil {
			b.log.Warnf("cmd set_power %q: %v", c.Value, err)
		}
	case "set_band":
		// antenna-select sends set_band on every radio band change (its
		// pa_follow). This amplifier follows the transceiver's CAT link, so
		// the request needs no action.
		b.log.Debugf("cmd set_band %q ignored: the amplifier follows the transceiver CAT", c.Value)
	default:
		b.log.Warnf("cmd: unknown action %q", c.Action)
	}
}

// Canonical maps an amplifier status to the canonical PA state.
func Canonical(st om.Status) paState {
	s := paState{
		Fault:        "none",
		DeviceOnline: true,
		TempC:        math.Round(st.TempC*10) / 10,
		Band:         BandForKHz(st.FreqKHz),
		Warning:      st.Warning,
	}
	switch {
	case st.HardFault:
		s.PaState = "FAULT"
	case st.Cooling:
		s.PaState, s.CooldownS = "COOLDOWN", st.CooldownS
	case st.WarmupS > 0:
		s.PaState, s.WarmupS = "WARMUP", st.WarmupS
	case !st.PowerOn:
		s.PaState = "OFF"
	case st.Operate && st.PTT:
		s.PaState = "OPR/TX"
	case st.Operate:
		s.PaState = "OPR/RX"
	default:
		s.PaState = "STANDBY"
	}
	s.Power = "off"
	if st.PowerOn || st.Cooling {
		s.Power = "on"
	}
	s.Mode, s.Keyed = "standby", "inhibited"
	switch s.PaState {
	case "OPR/TX":
		s.Mode, s.Keyed = "operate", "tx"
	case "OPR/RX":
		s.Mode, s.Keyed = "operate", "rx"
	}
	if st.Fault != "" {
		// The fault code tables are not decoded yet, so every fault is
		// "other"; the verbatim text is in error.
		s.Fault, s.Error = "other", st.Fault
	}
	if s.Keyed == "tx" {
		s.FwdPowerW, s.RflPowerW = st.FwdW, st.RflW
		s.SWR = swr(st.FwdW, st.RflW)
	}
	return s
}

// swr computes the VSWR from forward and reflected power (the vendor program
// does the same). Zero means no measurement.
func swr(fwd, rfl int) float64 {
	if fwd <= 0 {
		return 0
	}
	g := math.Sqrt(float64(rfl) / float64(fwd))
	if g >= 1 {
		return 99
	}
	return math.Round((1+g)/(1-g)*100) / 100
}

func (b *Bridge) shouldPublishLocked(s paState) bool {
	if s.Keyed == "tx" || s.Fault != "none" || !s.DeviceOnline {
		return true
	}
	p := b.lastPub
	if p.Mode != s.Mode || p.Band != s.Band || p.Keyed != s.Keyed || p.Fault != s.Fault ||
		p.PaState != s.PaState || p.Power != s.Power || p.DeviceOnline != s.DeviceOnline ||
		p.Error != s.Error || p.Warning != s.Warning || p.WarmupS != s.WarmupS || p.CooldownS != s.CooldownS || math.Abs(p.TempC-s.TempC) >= 1 {
		return true
	}
	return time.Since(b.lastPubAt) >= idleHeartbeat
}

func (b *Bridge) publishState(s paState) {
	data, err := json.Marshal(struct {
		TS string `json:"ts"`
		paState
	}{time.Now().UTC().Format(time.RFC3339), s})
	if err != nil {
		b.log.Errorf("marshal state: %v", err)
		return
	}
	_ = b.pub.Publish(schema.StateTopic(b.cfg.Site, b.cfg.Station, b.cfg.Slot), true, data)
}
