package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"flexbridge/internal/flexradio"
	"flexbridge/internal/ha"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"
)

// bandTransitionHold is the window after a set_band command during which
// slice-derived band changes are suppressed unless they match the target band.
// SmartSDR changes the panadapter band immediately, but the slice retunes
// asynchronously and emits intermediate status frames carrying the old
// frequency (now outside the target band). Without the hold, flexbridge
// derives a transient wrong band (e.g. 40m) and publishes it, causing
// antenna-select to chatter to the fallback antenna for a few milliseconds.
var bandTransitionHold = 750 * time.Millisecond

type bandTransition struct {
	target    string    // canonical band label we are waiting for, e.g. "15m"
	deadline  time.Time // hold expires here even if the pan never confirms
	pan       string    // pan handle the band change was sent to
	confirmed bool      // true once that pan reports band==target
}

// DefaultStateHeartbeat is how often the /state snapshot is republished while the
// radio link is live (see StateHeartbeat). 5 s sits well inside the 10 s
// freshness windows consumers key their liveness on.
const DefaultStateHeartbeat = 5 * time.Second

// Bridge owns the radio state model and translates radio events (TCP
// status frames) into MQTT publishes following the station integration model.
// All shared state is guarded by mu.
type Bridge struct {
	cfg Config
	pub sharedmqtt.Publisher
	log Logger

	mu          sync.RWMutex
	device      ha.Device
	commander   Commander // current radio command surface (nil while radio offline)
	interlock   flexradio.InterlockStatus
	slices      map[int]flexradio.SliceStatus
	sliceBand   map[int]string                    // per-slice last-derived band, used as the hysteresis prev for that slice
	pans        map[string]flexradio.PanStatus    // panadapters tracked via `sub pan all`, keyed by stream-id handle
	clients     map[string]flexradio.ClientStatus // SmartSDR clients tracked via `sub client all`, keyed by normalized handle
	micProfiles map[string]struct{}               // mic profile names from `profile mic info` → `profile mic list=` status frames
	tuStatus    flexradio.ATUStatus
	// The three sources of state.tuning, ORed by recomputeTuning: the ATU
	// running a tune cycle, the radio-level tuning= flag, and the TUNE carrier
	// (transmit tune=1, what SmartSDR's TUNE button keys).
	atuTuning   bool
	radioTuning bool
	txTune      bool
	state       radioState
	bandTx      *bandTransition // nil when no band transition is in progress
	splitRx     int             // slice A index while split (valid only while state.split)
	splitTx     int             // TX slice index while split (valid only while state.split)
	collapse    *splitCollapse  // split collapse planned by updateActiveSliceState, sent by handleSlice
	limitKnown  bool            // a set_rf_power_limit arrived this process (state.rfPowerLimit is authoritative)
	pa          paView          // last known hf/pa state, for the PA rule

	discoDone bool

	// Power-ceiling enforcer (powerlimit.go). limitKick wakes RunPowerLimit;
	// limSent/limTries are owned by the enforcer goroutine (not under mu).
	limitKick chan struct{}
	limSent   map[txCmd]time.Time
	limTries  map[txCmd]int
}

// Commander is the radio control surface the bridge drives from /cmd. The
// *flexradio.Client implements it; tests use a fake. Aliased here so the
// bridge package owns the /cmd dispatch without re-declaring the interface
// (same pattern as acom1200s-pa-bridge's `type Commander = acom.Commander`).
type Commander = flexradio.Commander

// cmdPayload is the /cmd JSON the bridge accepts, aliased to the shared
// convention (the argument rides under the `value` key, never under a key
// named after the action). Same pattern as acom1200s-pa-bridge.
type cmdPayload = schema.CmdPayload

// radioState is the mutable radio state held under Bridge.mu.
type radioState struct {
	freqHz         int64
	band           string
	mode           string               // canonical (NormalizeMode applied)
	txing          bool                 // true while interlock.Transmitting
	tuning         bool                 // true while ATU or radio is in tuning state
	drive          int                  // 0-100 transmit drive level
	deviceOnline   bool                 // true while the radio TCP link is up (handshake done)
	dvkStatus      string               // DVK: idle|recording|preview|playback|disabled (omitempty via statePayload)
	dvkID          int                  // DVK: active memory id (cleared on idle/disabled)
	dvkMemories    []dvkMemory          // DVK memory library sorted by id (copy-on-write; omitempty)
	micProfile     string               // mic profile currently loaded (active name; omitempty)
	micProfileList []string             // sorted available mic profile names (omitempty)
	split          bool                 // a TX slice exists that is not slice A (CAT's VFO A): split operation
	rxFreqHz       int64                // slice A's frequency while split (0 otherwise)
	rxBand         string               // slice A's derived band while split ("" otherwise)
	crossBand      bool                 // split with slice A on another ham band than the TX slice
	rxInput        string               // receive antenna of rxInputSlice, lowercased wire port (ant1|ant2|rx_a|xvta); "" unknown
	nb             flexradio.DSPSetting // noise blanker of rxInputSlice
	nr             flexradio.DSPSetting // noise reduction of rxInputSlice
	rfPower        optInt               // transmit rfpower (0-100 = W on the FLEX-8400), radio-reported
	tunePower      optInt               // transmit tunepower, radio-reported
	maxPowerLevel  optInt               // transmit max_power_level (radio-side ceiling), radio-reported
	rfPowerLimit   optInt               // power ceiling from set_rf_power_limit; survives Reset (see powerlimit.go)
}

// statePayload is the JSON shape published to <slot>/state (retained).
// band and mode are omitted (not published raw or as placeholders) when the
// frequency is unknown or the firmware mode has no canonical mapping.
// device_online is always present (true/false) so consumers can distinguish a
// live radio from a frozen snapshot left over from a disconnect — /status is
// the MQTT/LWT bridge liveness, not the radio link.
type statePayload struct {
	TS           string      `json:"ts"`
	FreqHz       int64       `json:"freq_hz"`
	Band         string      `json:"band,omitempty"`
	Mode         string      `json:"mode,omitempty"`
	TX           string      `json:"tx"` // "rx" | "tx"
	Tuning       bool        `json:"tuning"`
	Drive        int         `json:"drive"`                       // 0-100
	DeviceOnline bool        `json:"device_online"`               // radio link liveness
	DVKStatus    string      `json:"dvk_status,omitempty"`        // DVK operation (SmartSDR v4+)
	DVKID        int         `json:"dvk_id,omitempty"`            // active DVK memory id
	DVKMemories  []dvkMemory `json:"dvk_memories,omitempty"`      // DVK memory names/durations from the radio (dynamic; /state only)
	MicProfile   string      `json:"mic_profile,omitempty"`       // active mic profile name (SmartSDR native profile)
	MicProfiles  []string    `json:"mic_profiles,omitempty"`      // available mic profile names (dynamic; /state only)
	RFPowerW     *int        `json:"rf_power_w,omitempty"`        // radio RF power setting (W)
	TunePowerW   *int        `json:"tune_power_w,omitempty"`      // radio TUNE carrier power (W)
	MaxPowerW    *int        `json:"max_power_level_w,omitempty"` // radio-side max_power_level (W)
	RFLimitW     *int        `json:"rf_power_limit_w,omitempty"`  // bridge-enforced ceiling; absent = no ceiling
	Split        bool        `json:"split"`                       // the TX slice is not slice A (split operation)
	RxFreqHz     int64       `json:"rx_freq_hz,omitempty"`        // slice A frequency while split
	RxBand       string      `json:"rx_band,omitempty"`           // slice A band while split
	CrossBand    bool        `json:"cross_band"`                  // split across two ham bands (operator-intent warning)
	RxInput      string      `json:"rx_input,omitempty"`          // receive antenna of the slice being listened on (select_rx target)
	NB           *bool       `json:"nb,omitempty"`                // noise blanker of the rx_input slice; absent = not known
	NBLevel      *int        `json:"nb_level,omitempty"`          // 0-100; kept by the radio while nb is off
	NR           *bool       `json:"nr,omitempty"`                // noise reduction of the rx_input slice; absent = not known
	NRLevel      *int        `json:"nr_level,omitempty"`          // 0-100; kept by the radio while nr is off
}

// dvkMemory is one DVK memory slot as named on the radio (SmartSDR's DVK
// panel). duration_ms 0 means the slot holds no recording.
type dvkMemory struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	DurationMs int    `json:"duration_ms"`
}

// metaPayload is the JSON shape published to <slot>/meta (retained birth cert).
type metaPayload struct {
	Schema       string           `json:"schema"`
	Role         string           `json:"role"`
	Device       metaDevice       `json:"device"`
	Link         string           `json:"link,omitempty"`
	Location     string           `json:"location,omitempty"`
	Capabilities metaCapabilities `json:"capabilities"`
	Expose       *metaExpose      `json:"expose,omitempty"`
}

type metaDevice struct {
	Model    string `json:"model"`
	Serial   string `json:"serial"`
	Firmware string `json:"firmware,omitempty"`
}

// metaExpose is the consumer-neutral field surface (integration model §3.1, Appendix C).
// It carries NO consumer vocabulary (no device_class strings, no Jinja, no payload_on/off);
// consumers such as hadiscovery render their own representation from these neutral
// primitives. Radio tuning state is read-only except for band, which is a writable
// setpoint (set_band drives SmartSDR native band-stacking; /state.band stays derived
// from freq_hz). DVK playback is exposed as one-shot actions (buttons).
type metaExpose struct {
	Device  metaExposeDevice   `json:"device"`
	Fields  []metaExposeField  `json:"fields"`
	Actions []metaExposeAction `json:"actions,omitempty"`
}

// metaExposeAction describes a one-shot button (integration model Appendix C).
// Most actions are action-only: pressing the button publishes
// {"action":"<Action>"}. A value-carrying action adds a value_key so the
// consumer sends {"action":"<Action>","value":"<value>"}.
type metaExposeAction struct {
	Key     string       `json:"key"`
	Name    string       `json:"name"`
	Command *metaCommand `json:"command"`
}

// metaCommand describes how a write is encoded on /cmd (Appendix C). For DVK
// actions the command is action-only (no value_key): the memory index is
// encoded in the action name itself (dvk_play_1 .. dvk_play_12).
type metaCommand struct {
	Action    string `json:"action,omitempty"`
	ValueKey  string `json:"value_key,omitempty"`
	ValueType string `json:"value_type,omitempty"`
}

type metaExposeDevice struct {
	Name         string `json:"name,omitempty"`
	Model        string `json:"model,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	SWVersion    string `json:"sw_version,omitempty"`
	Area         string `json:"area,omitempty"`
}

// metaExposeField describes one /state field. type is number|enum|boolean|string.
// options_ref names a key in capabilities (e.g. "bands") that holds the enum options.
// on/off carry the boolean's state payload strings when the state holds strings, not a bool.
// writable + command mark a field as a setpoint: a consumer renders a control (e.g. a
// select for an enum) that publishes command on /cmd. The field's /state value may
// still be derived — e.g. band is writable (set_band triggers native band-stacking)
// yet /state.band remains derived from freq_hz (model §4 invariant).
type metaExposeField struct {
	Key        string       `json:"key"`
	Name       string       `json:"name"`
	Type       string       `json:"type"`
	Unit       string       `json:"unit,omitempty"`
	Class      string       `json:"class,omitempty"`
	StateClass string       `json:"state_class,omitempty"`
	OptionsRef string       `json:"options_ref,omitempty"`
	On         string       `json:"on,omitempty"`
	Off        string       `json:"off,omitempty"`
	Writable   bool         `json:"writable,omitempty"`
	Command    *metaCommand `json:"command,omitempty"`
}

type metaCapabilities struct {
	Bands     []string `json:"bands"`
	Modes     []string `json:"modes"`
	Receivers int      `json:"receivers"`
	Diversity bool     `json:"diversity"`
	AmpKey    bool     `json:"amp_key"`
	Tune      bool     `json:"tune"`
	BiasT     bool     `json:"bias_t"`
	RxInputs  []string `json:"rx_inputs,omitempty"`
	TxOutputs []string `json:"tx_outputs,omitempty"`
	// MaxPowerW is the radio's rated output (rfpower 0-100 maps to watts on it);
	// PowerLimit is the set_rf_power_limit mechanism (clamp|native|both).
	MaxPowerW  int    `json:"max_power_w,omitempty"`
	PowerLimit string `json:"power_limit,omitempty"`
}

// Config is the subset of config the bridge needs.
type Config struct {
	Site               string // e.g. "muehle"
	Station            string // e.g. "hf"
	Slot               string // e.g. "radio"
	Location           string // physical location label, e.g. "bauwagen"
	DiscoveryPrefix    string // e.g. "homeassistant"
	AvailTopic         string // <site>/<station>/<slot>/status  (LWT topic)
	PublishHADiscovery bool   // gate the legacy embedded HA discovery (model §9); default false
	// PowerLimitMechanism is how set_rf_power_limit is enforced:
	// clamp (default) | native | both — see powerlimit.go.
	PowerLimitMechanism string
	// PAOperateLimitW is the ceiling while the PA is in operate (palimit.go);
	// 0 turns the PA rule off.
	PAOperateLimitW int
	// AllowCrossBandSplit keeps a split alive when slice A changes band. The
	// default (false) collapses it: slice A takes the TX flag and the split
	// slice is removed, so RX and TX never end up on two bands by accident.
	AllowCrossBandSplit bool

	// BandTargetStation names the SmartSDR GUI client (station=, else program=)
	// whose panadapters set_band may change. Empty = the single GUI client that
	// owns pans; ambiguous (two or more) = no-op. See targetPanHandle.
	BandTargetStation string
}

// Logger is the minimal logging surface the bridge uses. Errorf is for
// lost state/data (publish or marshal failed, malformed frame dropped);
// Warnf is for degraded-but-recovering events (logging.md §3).
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
	Debugf(format string, args ...any)
}

// New constructs a Bridge.
func New(cfg Config, pub sharedmqtt.Publisher, log Logger) *Bridge {
	if cfg.PowerLimitMechanism == "" {
		cfg.PowerLimitMechanism = MechanismClamp
	}
	return &Bridge{
		cfg:         cfg,
		pub:         pub,
		log:         log,
		slices:      make(map[int]flexradio.SliceStatus),
		sliceBand:   make(map[int]string),
		pans:        make(map[string]flexradio.PanStatus),
		clients:     make(map[string]flexradio.ClientStatus),
		micProfiles: make(map[string]struct{}),
		limitKick:   make(chan struct{}, 1),
		limSent:     make(map[txCmd]time.Time),
		limTries:    make(map[txCmd]int),
	}
}

// SetCommander installs the radio command surface used to dispatch /cmd
// intent. Called from runOnce after a successful handshake (the *Client is
// per-connect-cycle, so the Commander is injected rather than passed in
// Config). Pass nil when the radio link is down so HandleCommand no-ops.
// A non-nil commander kicks the power-ceiling enforcer so a held ceiling is
// re-applied right after a radio (re)connect.
func (b *Bridge) SetCommander(c Commander) {
	b.mu.Lock()
	b.commander = c
	b.mu.Unlock()
	if c != nil {
		b.kickLimit()
	}
}

// SetDevice records the radio identity (called after a successful handshake).
// Triggers meta and HA discovery publication, and marks the radio link online
// in /state so consumers can distinguish a live radio from a frozen snapshot.
func (b *Bridge) SetDevice(d ha.Device) {
	b.mu.Lock()
	b.device = d
	b.discoDone = false
	b.state.deviceOnline = true
	snap := b.state
	b.mu.Unlock()
	b.publishMeta()
	b.publishStateSnapshot(snap)
	if b.cfg.PublishHADiscovery {
		b.PublishDiscovery()
	}
}

// MarkOnline marks the radio link online in /state after a successful
// handshake, whether or not the radio identified itself. SetDevice does the
// same when the `info` reply carried a serial; this covers a refused or
// unparsable `info` reply, where the radio is still fully controllable and
// /state, the heartbeat and the rigctld emulation must not report it offline.
// Publishes /state only when device_online changes.
func (b *Bridge) MarkOnline() {
	b.mu.Lock()
	changed := !b.state.deviceOnline
	b.state.deviceOnline = true
	snap := b.state
	b.mu.Unlock()
	if changed {
		b.publishStateSnapshot(snap)
	}
}

// Reset clears runtime radio state on disconnect/reconnect so stale values
// aren't carried over and all fields are republished on reconnect. It also
// publishes a /state snapshot with device_online=false (and zeroed radio
// values) so the bus sees the radio link go down — /state is otherwise
// on-change-only and would freeze on the last live values, hiding the
// disconnect from consumers that only watch /state.
func (b *Bridge) Reset() {
	b.mu.Lock()
	b.slices = make(map[int]flexradio.SliceStatus)
	b.sliceBand = make(map[int]string)
	b.pans = make(map[string]flexradio.PanStatus)
	b.clients = make(map[string]flexradio.ClientStatus)
	b.micProfiles = make(map[string]struct{})
	b.interlock = flexradio.InterlockStatus{}
	b.tuStatus = flexradio.ATUStatus{}
	b.atuTuning, b.radioTuning, b.txTune = false, false, false
	limit := b.state.rfPowerLimit
	b.state = radioState{}       // deviceOnline defaults false
	b.state.rfPowerLimit = limit // the ceiling outlives the radio link (powerlimit.go)
	b.commander = nil            // radio link down: /cmd must no-op
	b.bandTx = nil               // any pending band transition is abandoned
	b.discoDone = false
	snap := b.state
	b.mu.Unlock()
	b.publishStateSnapshot(snap)
}

// StateHeartbeat republishes the current /state snapshot on a ticker until ctx
// is cancelled, but only while the radio link is live (device_online). Everything
// else that publishes /state is change-gated, so a quiet RX band — someone
// listening without touching the VFO and not transmitting — produces no publishes
// at all for arbitrarily long. Consumers that derive liveness from message
// recency starve on that silence and cannot tell a quiet band from a dead
// link until some radio field changes, with no error surfaced. This
// ticker is the "link live" proof those consumers actually need; while the link
// is down, device_online=false in the frozen retained snapshot already tells
// them the link state, so the heartbeat deliberately skips instead of masking it.
// Run as `go b.StateHeartbeat(ctx, DefaultStateHeartbeat)` from the process
// lifetime (cmd/flexbridge/main.go), not per radio connection: it self-suspends
// on deviceOnline and resumes on the next handshake.
func (b *Bridge) StateHeartbeat(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultStateHeartbeat
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// A band-transition hold whose deadline passed without a pan
			// confirm is released here, so the band is re-derived even when
			// no further slice frame arrives.
			b.releaseBandHold(b.expiredBandHold(time.Now()))
			b.mu.RLock()
			live := b.state.deviceOnline
			snap := b.state
			b.mu.RUnlock()
			if !live {
				continue
			}
			b.publishStateSnapshot(snap)
		}
	}
}

// ------------------------------------------------------------------
// Status handling (TCP API)
// ------------------------------------------------------------------

// HandleStatus routes a parsed SmartSDR status frame.
func (b *Bridge) HandleStatus(f flexradio.Frame) {
	switch f.Topic {
	case "interlock":
		b.handleInterlock(f)
	case "slice":
		b.handleSlice(f)
	case "display": // SmartSDR panadapter status topic is the two-word "display pan"
		b.handlePan(f)
	case "client":
		b.handleClient(f)
	case "atu":
		b.handleATU(f)
	case "radio":
		b.handleRadio(f)
	case "dvk":
		b.handleDVK(f)
	case "profile": // SmartSDR mic profile list/active (reply to `profile mic info`)
		b.handleProfile(f)
	case "transmit": // rfpower/tunepower/max_power_level (sub tx all), for the power ceiling
		b.handleTransmit(f)
	}
}

// HandleReply logs the radio's reply to a command the bridge sent. A refused
// command is a Warn with the radio's code and message: before this, `Send`
// dropped every reply, so a tune the radio refused left no trace in the log
// (2026-11-14: set_freq logged, radio never moved). Accepted commands are
// logged at Info, except the handshake subscriptions, which are not operator
// intent. Called from the radio read loop; it must not block.
func (b *Bridge) HandleReply(r flexradio.Reply) {
	if !r.OK() {
		if bestEffortCmds[r.Command] {
			// Optional capabilities: a v3 or unlicensed radio refuses them on
			// every connect, which is expected, not a fault.
			b.log.Infof("radio refused optional command: cmd=%q code=0x%08X msg=%q", r.Command, r.Code, r.Message)
			return
		}
		b.log.Warnf("radio refused command: cmd=%q code=0x%08X msg=%q", r.Command, r.Code, r.Message)
		return
	}
	if r.Command == "" || bestEffortCmds[r.Command] || strings.HasPrefix(r.Command, "sub ") {
		return
	}
	b.log.Infof("radio accepted command: cmd=%q", r.Command)
	b.applyAcceptedSliceCmd(r.Command)
	b.applyAcceptedTransmitCmd(r.Command)
}

// applyAcceptedTransmitCmd applies an accepted `transmit set k=v …` (rfpower,
// tunepower, max_power_level) to the bridge's own transmit state, for the same
// reason as applyAcceptedSliceCmd: SmartSDR may not send the status of a change
// back to the client that made it. Without this, set_rf_power never showed on
// /state.rf_power_w and the ceiling enforcer kept seeing the old rfpower, so it
// resent `transmit set rfpower=<L>` every tick and Warned "radio has not
// confirmed". If the radio does echo the change, the echo carries the same
// values and changes nothing. A later transmit status frame overrides this.
func (b *Bridge) applyAcceptedTransmitCmd(cmd string) {
	words := strings.Fields(cmd)
	if len(words) < 3 || words[0] != "transmit" || words[1] != "set" {
		return
	}
	var fields []string
	for _, w := range words[2:] {
		if strings.Contains(w, "=") {
			fields = append(fields, w)
		}
	}
	if len(fields) == 0 {
		return
	}
	f, err := flexradio.ParseFrame("S0|transmit " + strings.Join(fields, " "))
	if err != nil {
		return
	}
	b.handleTransmit(f)
}

// applyAcceptedSliceCmd applies an accepted slice command to the bridge's own
// slice model, as FlexLib does. SmartSDR does not send the slice status of a
// change back to the client that commanded it: other clients see the new
// frequency, the commanding client does not. Without this, a set_freq moved the
// radio but /state kept the old frequency (live 2026-11-14 16:38: flexbridge
// tuned slice 0 to 14.280 MHz, /state stayed on 14.226 MHz until another
// client's `sub slice all` dump), and every consumer of /state, antennaselect
// included, believed the radio had not moved. A later status frame for the
// slice (from the radio or another client's change) overrides this.
//
// Handled: `slice tune <idx> <MHz> …` (→ RF_frequency) and
// `slice set <idx> k=v …` (fields as the radio reports them). Only a tracked
// slice is updated, so an accepted command cannot create a phantom slice.
func (b *Bridge) applyAcceptedSliceCmd(cmd string) {
	words := strings.Fields(cmd)
	if len(words) < 3 || words[0] != "slice" {
		return
	}
	idx, err := strconv.Atoi(words[2])
	if err != nil {
		return
	}
	if words[1] == "remove" {
		b.applySliceRemoved(idx)
		return
	}
	if len(words) < 4 {
		return
	}
	var fields []string
	switch words[1] {
	case "tune":
		if _, err := strconv.ParseFloat(words[3], 64); err != nil {
			return
		}
		fields = []string{"RF_frequency=" + words[3]}
	case "set":
		for _, w := range words[3:] {
			if strings.Contains(w, "=") {
				fields = append(fields, w)
			}
		}
	default:
		return
	}
	if len(fields) == 0 {
		return
	}
	b.mu.RLock()
	_, tracked := b.slices[idx]
	b.mu.RUnlock()
	if !tracked {
		return
	}
	f, err := flexradio.ParseFrame("S0|slice " + strconv.Itoa(idx) + " " + strings.Join(fields, " "))
	if err != nil {
		return
	}
	if f.Fields["tx"] == "1" {
		// One TX slice per radio: the radio clears the flag on the old TX
		// slice, but, as above, does not tell the commanding client.
		b.clearOtherTX(idx)
	}
	b.handleSlice(f)
}

// clearOtherTX drops the TX flag from every tracked slice except idx.
func (b *Bridge) clearOtherTX(idx int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, s := range b.slices {
		if i != idx && s.TX {
			s.TX = false
			b.slices[i] = s
		}
	}
}

// applySliceRemoved applies an accepted `slice remove <idx>` to the slice
// model, the same way a radio removal frame does (handleSlice).
func (b *Bridge) applySliceRemoved(idx int) {
	b.mu.RLock()
	_, tracked := b.slices[idx]
	b.mu.RUnlock()
	if !tracked {
		return
	}
	f, err := flexradio.ParseFrame("S0|slice " + strconv.Itoa(idx) + " in_use=0")
	if err != nil {
		return
	}
	b.handleSlice(f)
}

// bestEffortCmds are handshake commands a radio may legitimately refuse.
var bestEffortCmds = map[string]bool{
	"sub dvk all":      true,
	"profile mic info": true,
}

// handleProfile tracks mic profiles from "profile" status frames. SmartSDR does
// not broadcast profiles via subscriptions; the bridge queries the list by
// sending `profile mic info` (in the handshake and after a save), and the radio
// replies with a `profile mic list=Name^Other Name^…` status frame — an
// authoritative full snapshot of the available mic profiles (caret-delimited;
// names may contain spaces). A `profile mic current=<name>` frame would carry
// the active profile, but SmartSDR does not emit one for mic profiles (mic
// profiles are load-only presets with no "current" pointer, unlike global
// profiles), so the active mic name is tracked client-side as "last loaded via
// set_mic_profile" (see HandleCommand). Non-mic profile types (global/transmit)
// and the importing=/exporting= transfer flags are ignored.
func (b *Bridge) handleProfile(f flexradio.Frame) {
	ps := flexradio.ParseProfile(f.RawBody)
	if ps.Type != "mic" {
		return // only mic profiles are tracked
	}
	if ps.IsList {
		// Full-snapshot replacement: rebuild the known set from the list.
		newSet := make(map[string]struct{}, len(ps.Names))
		for _, n := range ps.Names {
			newSet[n] = struct{}{}
		}
		newList := sortedKeys(newSet)
		b.mu.Lock()
		listChanged := !stringSliceEqual(b.state.micProfileList, newList)
		// If the client-tracked active name is no longer in the list, drop it.
		activeChanged := false
		if b.state.micProfile != "" {
			if _, ok := newSet[b.state.micProfile]; !ok {
				b.state.micProfile = ""
				activeChanged = true
			}
		}
		b.micProfiles = newSet
		b.state.micProfileList = newList
		snap := b.state
		b.mu.Unlock()
		if listChanged || activeChanged {
			b.publishStateSnapshot(snap)
		}
		return
	}
	if ps.IsCurrent {
		// Defensive: mic does not emit current= on current firmware, but honor
		// it if a revision does, so the active name follows the radio.
		b.mu.Lock()
		changed := b.state.micProfile != ps.Current
		if changed {
			b.state.micProfile = ps.Current
		}
		snap := b.state
		b.mu.Unlock()
		if changed {
			b.publishStateSnapshot(snap)
		}
	}
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func stringSliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// handleDVK updates the DVK state from a "dvk" status frame (SmartSDR v4+,
// subscribed via `sub dvk all`). status= frames carry playback state
// (idle/disabled clears the active id); added/updated/deleted frames maintain
// the memory library (names + durations) so consumers can label the play
// buttons with the names set in SmartSDR.
func (b *Bridge) handleDVK(f flexradio.Frame) {
	ds := flexradio.ParseDVK(f.RawBody)
	if ds.HasMemory {
		b.handleDVKMemory(ds)
		return
	}
	if !ds.HasStatus {
		b.log.Debugf("dvk unrecognized frame: %s", f.RawBody)
		return
	}
	b.mu.Lock()
	// idle/disabled ⇒ no active memory; clear the id even if the frame carries one.
	newID := ds.ID
	if ds.Status == "idle" || ds.Status == "disabled" {
		newID = 0
	}
	changed := b.state.dvkStatus != ds.Status || b.state.dvkID != newID
	if changed {
		b.state.dvkStatus = ds.Status
		b.state.dvkID = newID
	}
	snap := b.state
	b.mu.Unlock()

	if changed {
		b.publishStateSnapshot(snap)
	}
}

// handleDVKMemory applies one memory-library frame (add/update or delete) to
// the sorted dvkMemories list. The radio answers `sub dvk all` with one
// `added` frame per slot, so the list fills right after the handshake.
func (b *Bridge) handleDVKMemory(ds flexradio.DVKStatus) {
	b.mu.Lock()
	old := b.state.dvkMemories
	next := make([]dvkMemory, 0, len(old)+1)
	found, changed := false, false
	for _, m := range old {
		if m.ID != ds.ID {
			next = append(next, m)
			continue
		}
		found = true
		if ds.Deleted {
			changed = true
			continue
		}
		upd := dvkMemory{ID: ds.ID, Name: ds.Name, DurationMs: ds.DurationMs}
		changed = upd != m
		next = append(next, upd)
	}
	if !found && !ds.Deleted {
		next = append(next, dvkMemory{ID: ds.ID, Name: ds.Name, DurationMs: ds.DurationMs})
		sort.Slice(next, func(i, j int) bool { return next[i].ID < next[j].ID })
		changed = true
	}
	if changed {
		if len(next) == 0 {
			next = nil
		}
		b.state.dvkMemories = next
	}
	snap := b.state
	b.mu.Unlock()
	if changed {
		b.publishStateSnapshot(snap)
	}
}

// handleInterlock updates the TX state in the radio snapshot.
func (b *Bridge) handleInterlock(f flexradio.Frame) {
	is := flexradio.ParseInterlock(joinArgsFields(f))
	b.mu.Lock()
	prev := b.interlock
	b.interlock = is
	changed := prev.Transmitting != is.Transmitting
	if changed {
		b.state.txing = is.Transmitting
	}
	snap := b.state
	b.mu.Unlock()

	if changed {
		b.publishStateSnapshot(snap)
	}
}

// handleSlice updates per-slice state and, if the active/TX slice changed,
// republishes the radio state snapshot.
func (b *Bridge) handleSlice(f flexradio.Frame) {
	var idx int
	if args := strings.Fields(f.TopicArgs); len(args) > 0 {
		idx, _ = strconv.Atoi(args[0])
	}
	b.mu.RLock()
	prev := b.slices[idx]
	b.mu.RUnlock()

	raw := fieldsString(f)
	s, err := flexradio.ParseSlice(f.TopicArgs, raw, prev)
	if err != nil {
		// Malformed frame dropped: state was not updated from it.
		b.log.Errorf("parse slice: %v", err)
		return
	}

	b.mu.Lock()
	if isSliceRemoval(f) {
		// SmartSDR signals slice removal either as a bare "removed" topic-arg
		// (S|slice <n> <r> removed) or via in_use=0 / removed=1. The bridge must
		// delete the entry; otherwise a stale slice with TX=true or Active=true
		// lingers forever (the map is only cleared on Reset), and
		// resolveActiveSlice would keep selecting a phantom slice — publishing
		// its frozen frequency and jumping the bus between the phantom and the
		// real slice on every frame (Go map iteration order is randomized).
		delete(b.slices, idx)
		delete(b.sliceBand, idx)
	} else {
		b.slices[s.Index] = s
		// Track each slice's band with its OWN previous band as hysteresis prev,
		// updated on every frame for that slice (active or not). Using the
		// single global b.state.band as the hysteresis prev meant switching the
		// active slice between two slices clobbered the held band of an
		// edge-dwelling slice — re-exposing the band-edge chatter that
		// BandEdgeHysteresisHz exists to prevent.
		b.sliceBand[s.Index] = flexradio.BandForFreqWithPrev(s.FreqHz, b.sliceBand[s.Index])
	}
	changed := b.updateActiveSliceState()
	snap := b.state
	collapse, cmd := b.collapse, b.commander
	b.collapse = nil
	b.mu.Unlock()

	if changed {
		b.log.Debugf("slice update idx=%d raw=%q -> freq_hz=%d band=%q mode=%q tx=%v",
			idx, raw, snap.freqHz, snap.band, snap.mode, snap.txing)
		b.publishStateSnapshot(snap)
	}
	if collapse != nil && cmd != nil {
		b.log.Warnf("split band change: slice %d (A) moved %s -> %s while slice %d transmits on %s; collapsing split",
			collapse.rx, collapse.fromBand, collapse.toBand, collapse.tx, collapse.txBand)
		b.collapseSplit(cmd, collapse.rx, collapse.tx)
	}
}

// splitCollapse is a split that slice A left by changing band: rx is slice A,
// tx the split (TX) slice.
type splitCollapse struct {
	rx, tx                   int
	fromBand, toBand, txBand string
}

// collapseSplit ends a split: slice A (rx) takes the TX flag, then the split
// slice (tx) is removed — what SmartSDR's own SPLIT button does when it is
// switched off. TX moves first so the radio is never left without a TX slice.
// Fire-and-forget like every Commander call; the accepted replies update the
// bridge's slice model (applyAcceptedSliceCmd), the refused ones are Warns.
func (b *Bridge) collapseSplit(cmd Commander, rx, tx int) {
	if err := cmd.SetSliceTX(rx); err != nil {
		b.log.Warnf("split collapse: tx to slice %d: %v", rx, err)
		return
	}
	if err := cmd.RemoveSlice(tx); err != nil {
		b.log.Warnf("split collapse: remove slice %d: %v", tx, err)
	}
}

// isSliceRemoval reports whether a slice status frame signals that the slice
// has been removed/torn down. SmartSDR encodings handled (confirm the live
// format with a capture; both are covered):
//   - a bare "removed" trailing topic-arg:  S|slice <n> <r> removed
//   - in_use=0 (slice no longer in use):   S|slice <n> <r> in_use=0 ...
//   - removed=1 (explicit flag):           S|slice <n> <r> removed=1
func isSliceRemoval(f flexradio.Frame) bool {
	for _, a := range strings.Fields(f.TopicArgs) {
		if a == "removed" {
			return true
		}
	}
	if v, ok := f.Fields["in_use"]; ok && v == "0" {
		return true
	}
	if v, ok := f.Fields["removed"]; ok && v == "1" {
		return true
	}
	return false
}

// handlePan tracks panadapters from "pan" status frames (subscribed via
// `sub pan all`). The pan stream-id handle is the leading topic arg and is
// kept as a raw hex string — `display pan s <handle> band=N` takes it verbatim.
// The bridge needs the handle to drive band changes; band/center are tracked
// for observability and to confirm a band change took effect. Pan removal is
// signalled the same way as slice removal (bare "removed" arg or in_use=0).
func (b *Bridge) handlePan(f flexradio.Frame) {
	// The "display" topic covers pan/panafall/panf; only "pan" carries the
	// panadapter handle we need for band changes.
	args := strings.Fields(f.TopicArgs)
	if len(args) == 0 || args[0] != "pan" {
		return
	}
	if isPanRemoval(f) {
		handle := panHandleArg(f)
		if handle == "" {
			return
		}
		b.mu.Lock()
		_, existed := b.pans[handle]
		delete(b.pans, handle)
		b.mu.Unlock()
		if existed {
			b.log.Infof("panadapter removed handle=%s", handle)
		}
		return
	}
	handle := panHandleArg(f)
	b.mu.Lock()
	prev, existed := b.pans[handle]
	p := flexradio.ParsePan(f.TopicArgs, fieldsString(f), prev)
	if p.Handle == "" {
		b.mu.Unlock()
		return
	}
	b.pans[p.Handle] = p
	// The commanded panadapter reporting the target band confirms the band
	// change and releases the transition hold early. This prevents the hold from
	// suppressing legitimate retunes once the new band is reached. Only the pan
	// the command went to counts: another GUI client's pan already on that band
	// must not release the hold.
	var confirmed *bandTransition
	if b.bandTx != nil && p.Band != 0 && p.Handle == b.bandTx.pan {
		if bandLabel, ok := flexradio.BandLabelForNumber(p.Band); ok && bandLabel == b.bandTx.target {
			b.bandTx.confirmed = true
			confirmed = b.bandTx
		}
	}
	b.mu.Unlock()
	if confirmed != nil {
		b.releaseBandHold(confirmed)
	}
	if !existed {
		// Info-level so a default (info) log confirms the pan subscription is
		// delivering without bumping log.level to debug.
		b.log.Infof("panadapter tracked handle=%s client=%s center_hz=%d", p.Handle, p.ClientHandle, p.CenterHz)
	} else {
		b.log.Debugf("pan update handle=%s center_hz=%d band=%d", p.Handle, p.CenterHz, p.Band)
	}
}

// handleClient tracks SmartSDR clients from "client" status frames (subscribed
// via `sub client all`): handle → program/station. set_band uses this to find
// the configured GUI client's panadapters. A "disconnected" frame removes the
// client; the radio tears down its pans/slices with their own removal frames.
func (b *Bridge) handleClient(f flexradio.Frame) {
	args := strings.Fields(f.TopicArgs)
	if len(args) == 0 {
		return
	}
	handle := flexradio.NormalizeClientHandle(args[0])
	b.mu.Lock()
	prev, existed := b.clients[handle]
	c, ok := flexradio.ParseClient(f.TopicArgs, fieldsString(f), prev)
	if !ok {
		b.mu.Unlock()
		return
	}
	if !c.Connected {
		delete(b.clients, c.Handle)
	} else {
		b.clients[c.Handle] = c
	}
	b.mu.Unlock()
	switch {
	case !c.Connected && existed:
		b.log.Infof("smartsdr client disconnected handle=%s program=%q station=%q", c.Handle, c.Program, c.Station)
	case c.Connected && !existed:
		b.log.Infof("smartsdr client connected handle=%s program=%q station=%q", c.Handle, c.Program, c.Station)
	}
}

// panHandleArg returns the pan stream-id handle from a "display pan" frame's
// topic args ("pan <stream_id> ..."), or "" if absent.
func panHandleArg(f flexradio.Frame) string {
	args := strings.Fields(f.TopicArgs)
	if len(args) >= 2 && args[0] == "pan" {
		return args[1]
	}
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

// isPanRemoval reports whether a pan status frame signals the panadapter has
// been torn down. Same encodings as slice removal (isSliceRemoval).
func isPanRemoval(f flexradio.Frame) bool {
	for _, a := range strings.Fields(f.TopicArgs) {
		if a == "removed" {
			return true
		}
	}
	if v, ok := f.Fields["in_use"]; ok && v == "0" {
		return true
	}
	if v, ok := f.Fields["removed"]; ok && v == "1" {
		return true
	}
	return false
}

// releaseBandHold ends the band-transition hold tx (if it is still the
// current one) and re-derives /state from the tracked slices. Without this the
// last snapshot taken under the hold (new freq_hz, old band) would stay
// published, and be republished by the heartbeat, until the next slice frame,
// which on a quiet radio may never come. Called when the commanded pan
// confirms the band and, from StateHeartbeat, when the hold's deadline passed.
// Must be called without b.mu held.
func (b *Bridge) releaseBandHold(tx *bandTransition) {
	b.mu.Lock()
	if tx == nil || b.bandTx != tx {
		b.mu.Unlock()
		return
	}
	b.bandTx = nil
	changed := b.updateActiveSliceState()
	snap := b.state
	collapse, cmd := b.collapse, b.commander
	b.collapse = nil
	b.mu.Unlock()

	if changed {
		b.publishStateSnapshot(snap)
	}
	if collapse != nil && cmd != nil {
		b.log.Warnf("split band change: slice %d (A) moved %s -> %s while slice %d transmits on %s; collapsing split",
			collapse.rx, collapse.fromBand, collapse.toBand, collapse.tx, collapse.txBand)
		b.collapseSplit(cmd, collapse.rx, collapse.tx)
	}
}

// expiredBandHold returns the current band-transition hold if its deadline
// has passed, else nil.
func (b *Bridge) expiredBandHold(now time.Time) *bandTransition {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if tx := b.bandTx; tx != nil && !now.Before(tx.deadline) {
		return tx
	}
	return nil
}

// updateActiveSliceState updates b.state from the current TX/active slice.
// Must be called with b.mu held. Returns true if state changed.
func (b *Bridge) updateActiveSliceState() bool {
	active, ok := resolveActiveSlice(b.slices)
	if !ok {
		return false
	}
	newFreq := active.FreqHz
	// The hysteresis prev is this active slice's own tracked band, not the
	// global published band — see handleSlice for why.
	newBand := b.sliceBand[active.Index]
	newMode := flexradio.NormalizeMode(active.Mode)

	// Band-transition hold: after a set_band command, suppress slice-derived
	// band changes that don't match the target until the panadapter confirms the
	// new band or the hold times out. We still publish frequency/mode updates
	// that are inside the target band, and we always publish once the hold ends.
	if tx := b.bandTx; tx != nil {
		now := time.Now()
		if !tx.confirmed && now.Before(tx.deadline) {
			if newBand != tx.target {
				// Keep the previous band so downstream consumers do not act on the
				// transient old frequency. Frequency and mode are still allowed to
				// update if they belong to the target band.
				newBand = b.state.band
			}
		} else {
			// Hold expired or confirmed: clear it and accept the derived band.
			b.bandTx = nil
		}
	}

	// Split: the TX slice is not slice A. /state keeps following the TX slice
	// (that is where RF goes and what the antenna chain tunes for); slice A —
	// what the operator and the logger's CAT call VFO A — rides along as the RX
	// side so consumers can tell when the two sit on different bands. Only a
	// real TX flag makes a split: with no TX slice `active` is the active slice
	// and there is no second VFO to compare against.
	var (
		newSplit  bool
		newRxFreq int64
		newRxBand string
		newCross  bool
	)
	if rx, ok := resolveRxSlice(b.slices); ok && active.TX && rx.Index != active.Index {
		newSplit = true
		newRxFreq = rx.FreqHz
		newRxBand = b.sliceBand[rx.Index]
		// gen/unknown/empty is "no information", never a mismatch.
		newCross = isHamBand(newRxBand) && isHamBand(newBand) && newRxBand != newBand
		// Band change while split: slice A (the slice the logger's spot click
		// and set_freq tune) moved to another band and the split slice stayed
		// on the old one. Unless cross-band split is allowed, plan a collapse:
		// slice A takes TX and the split slice goes. Only slice A moving
		// triggers it, so a cross-band split built by tuning the TX slice
		// (60 m cross-band DX) stays.
		if newCross && !b.cfg.AllowCrossBandSplit && b.state.split &&
			b.splitRx == rx.Index && b.splitTx == active.Index &&
			newRxBand != b.state.rxBand {
			b.collapse = &splitCollapse{rx: rx.Index, tx: active.Index,
				fromBand: b.state.rxBand, toBand: newRxBand, txBand: newBand}
		}
		b.splitRx, b.splitTx = rx.Index, active.Index
	}

	var (
		newRxInput   string
		newNB, newNR flexradio.DSPSetting
	)
	if s, ok := rxInputSlice(b.slices); ok {
		newRxInput = strings.ToLower(s.RxAnt)
		newNB, newNR = s.NB, s.NR
	}

	if b.state.freqHz == newFreq && b.state.mode == newMode && b.state.band == newBand &&
		b.state.split == newSplit && b.state.rxFreqHz == newRxFreq &&
		b.state.rxBand == newRxBand && b.state.crossBand == newCross &&
		b.state.rxInput == newRxInput &&
		b.state.nb == newNB && b.state.nr == newNR {
		return false
	}
	// A nonzero frequency that is reported as "gen" or "unknown" after hysteresis
	// means the radio is genuinely outside ham allocations (or sent a transient
	// invalid value). Warn so bad raw data is visible.
	if newFreq > 0 && (newBand == "unknown" || newBand == "gen") {
		b.log.Warnf("out-of-band frequency from radio: freq_hz=%d band=%q", newFreq, newBand)
	}
	// One Warn per cross-band edge (logging.md: degraded, operator-visible), an
	// Info when it clears — not one line per VFO step while it lasts.
	if newCross && !b.state.crossBand {
		b.log.Warnf("split cross-band: rx(slice A)=%s %d Hz, tx=%s %d Hz", newRxBand, newRxFreq, newBand, newFreq)
	} else if !newCross && b.state.crossBand {
		b.log.Infof("split cross-band cleared: split=%v band=%s", newSplit, newBand)
	}
	b.state.freqHz = newFreq
	b.state.band = newBand
	b.state.mode = newMode
	b.state.split = newSplit
	b.state.rxFreqHz = newRxFreq
	b.state.rxBand = newRxBand
	b.state.crossBand = newCross
	b.state.rxInput = newRxInput
	b.state.nb, b.state.nr = newNB, newNR
	return true
}

// set_freq accepts 1.8–54 MHz: the amateur HF/6 m range, so a stray value
// cannot send the receiver to a nonsense frequency.
const (
	setFreqMinHz = 1_800_000
	setFreqMaxHz = 54_000_000
)

// rxInputSlice returns the slice whose receive antenna, noise blanker and noise
// reduction /state reports (rx_input, nb, nr) and select_rx, set_nb and set_nr
// change: the active slice (the one /state follows),
// except in split, where it is slice A — the slice the operator listens on.
// The receive antenna belongs to the receiver, not to the TX slice. Uses the
// same split predicate as updateActiveSliceState.
func rxInputSlice(slices map[int]flexradio.SliceStatus) (flexradio.SliceStatus, bool) {
	active, ok := resolveActiveSlice(slices)
	if !ok {
		return flexradio.SliceStatus{}, false
	}
	if rx, ok := resolveRxSlice(slices); ok && active.TX && rx.Index != active.Index {
		return rx, true
	}
	return active, true
}

// resolveRxSlice returns slice A — the slice SmartSDR letters "A", which is
// what CAT (and so the contest logger) calls VFO A and tunes on a spot click.
// Falls back to the lowest slice index when no frame has carried an
// index_letter yet (older firmware / before the first full status). ok is
// false with no slices tracked.
func resolveRxSlice(slices map[int]flexradio.SliceStatus) (flexradio.SliceStatus, bool) {
	var best flexradio.SliceStatus
	found := false
	for _, s := range slices {
		if s.Letter == "A" {
			return s, true
		}
		if !found || s.Index < best.Index {
			best = s
			found = true
		}
	}
	return best, found
}

// isHamBand reports whether a derived band label is a real allocation (not
// the no-information labels "", "gen", "unknown").
func isHamBand(band string) bool {
	return band != "" && band != "gen" && band != "unknown"
}

// resolveActiveSlice returns the slice that drives the radio state.
// Prefers the TX slice; falls back to the Active slice.
//
// Selection is DETERMINISTIC: among TX slices the lowest Index wins, and if
// none, among Active slices the lowest Index wins. Go map iteration order is
// randomized, so returning the "first" match found while ranging the map
// would make freq_hz/band/mode a coin flip per frame whenever two slices match
// the predicate — e.g. two RX panadapters both active=1 with no TX slice, or a
// stale TX slice left in the map (see isSliceRemoval). The lowest-index
// tiebreaker keeps the published state stable across reads.
func resolveActiveSlice(slices map[int]flexradio.SliceStatus) (flexradio.SliceStatus, bool) {
	var best flexradio.SliceStatus
	found := false
	for _, s := range slices {
		if s.TX && (!found || s.Index < best.Index) {
			best = s
			found = true
		}
	}
	if found {
		return best, true
	}
	for _, s := range slices {
		if s.Active && (!found || s.Index < best.Index) {
			best = s
			found = true
		}
	}
	if found {
		return best, true
	}
	return flexradio.SliceStatus{}, false
}

// recomputeTuning sets state.tuning to the OR of its live sources (ATU tune
// cycle, radio tuning=, transmit tune=) so one source clearing cannot hide
// another that is still active. Must be called with b.mu held. Returns true
// if state.tuning changed.
func (b *Bridge) recomputeTuning() bool {
	t := b.atuTuning || b.radioTuning || b.txTune
	if b.state.tuning == t {
		return false
	}
	b.state.tuning = t
	return true
}

// handleATU updates the tuning flag when the ATU transitions into or out of
// a tune cycle (FlexLib status TUNE_IN_PROGRESS).
func (b *Bridge) handleATU(f flexradio.Frame) {
	st := flexradio.ParseATU(joinArgsFields(f))
	b.mu.Lock()
	b.tuStatus = st
	b.atuTuning = st.Tuning()
	changed := b.recomputeTuning()
	snap := b.state
	b.mu.Unlock()

	if changed {
		b.publishStateSnapshot(snap)
	}
}

// handleRadio updates drive level and radio-level tuning flag.
func (b *Bridge) handleRadio(f flexradio.Frame) {
	fs := fieldsString(f)
	b.mu.Lock()
	changed := false
	if drive, ok := flexradio.ParseDrive(fs); ok && b.state.drive != drive {
		b.state.drive = drive
		changed = true
	}
	if tuning, ok := flexradio.ParseRadioTuning(fs); ok {
		b.radioTuning = tuning
		if b.recomputeTuning() {
			changed = true
		}
	}
	snap := b.state
	b.mu.Unlock()

	if changed {
		b.publishStateSnapshot(snap)
	}
}

// ------------------------------------------------------------------
// Command handling (/cmd → radio)
// ------------------------------------------------------------------

// HandleCommand parses a /cmd JSON payload and dispatches it to the radio
// via the Commander. Unknown/invalid actions are logged and dropped. No ack
// is published — consumers observe the result on /state (dvk_status/dvk_id,
// freq_hz/band/mode), per the stationa fire-and-observe plane discipline.
//
// Accepted actions (muehle/hf/radio/cmd, NOT retained — one-shot intents):
//
//	{"action":"dvk_play_<N>"}   play DVK memory N (1-12); keys TX
//	{"action":"dvk_play","value":"N"}  same, value form (scripts/Node-RED)
//	{"action":"dvk_stop","value":"N"}   stop memory N
//	{"action":"dvk_stop"}              stop the currently-active memory (from /state)
//	{"action":"set_band","value":"20m"} native band-stacking: radio restores the
//	                                   last-used freq/mode for that band
//	{"action":"set_mode","value":"cw"|"usb"|"lsb"} set the TX/active slice's
//	                                   mode (slice set <idx> mode=<MODE>)
//	{"action":"set_mic_profile","value":"<name>"} load mic profile <name> (SmartSDR
//	                                   native profile mic load)
//	{"action":"set_rf_power_limit","value":"40"|"off"} power CEILING in watts,
//	                                   enforced bridge-locally (powerlimit.go);
//	                                   accepted while the radio is offline
//	{"action":"set_rf_power","value":"0".."100"} RF power SETPOINT in watts
//	                                   (transmit set rfpower=<n>), clamped to an
//	                                   active ceiling; no-op while the radio is offline
//	{"action":"set_nb","value":"on"|"off"|"0".."100"} noise blanker of the slice
//	                                   listened on; a level from 1 also turns it
//	                                   on, "0" turns it off
//	{"action":"set_nr","value":...}    noise reduction, same values
func (b *Bridge) HandleCommand(payload []byte) {
	var c cmdPayload
	if err := json.Unmarshal(payload, &c); err != nil {
		b.log.Warnf("cmd: parse: %v", err)
		return
	}
	if c.Action == "set_rf_power_limit" {
		if b.cfg.PAOperateLimitW > 0 {
			b.log.Warnf("cmd set_rf_power_limit: refused, the ceiling follows the PA mode (power_limit.pa_operate_w)")
			return
		}
		// Before the commander check: the ceiling must be held while the radio
		// is down so it is in force the moment the radio reconnects.
		b.setPowerLimit(c.Value)
		return
	}
	if c.Action == "set_rf_power" {
		b.setRFPower(c.Value)
		return
	}
	b.mu.RLock()
	cmd := b.commander
	mode := b.state.mode
	activeID := b.state.dvkID
	b.mu.RUnlock()
	if cmd == nil {
		b.log.Warnf("cmd: radio offline (no commander)")
		return
	}

	switch {
	case c.Action == "dvk_play":
		id := parseDVKID(c.Value, 1, 12)
		if id == 0 {
			b.log.Warnf("cmd dvk_play: bad memory %q", c.Value)
			return
		}
		if !isVoiceMode(mode) {
			b.log.Debugf("cmd dvk_play: TX mode %q is not a voice mode; radio may refuse", mode)
		}
		if err := cmd.DVKPlay(id); err != nil {
			b.log.Warnf("cmd dvk_play: %v", err)
		}

	case strings.HasPrefix(c.Action, "dvk_play_"):
		id := parseDVKID(strings.TrimPrefix(c.Action, "dvk_play_"), 1, 12)
		if id == 0 {
			b.log.Warnf("cmd %s: bad memory", c.Action)
			return
		}
		if err := cmd.DVKPlay(id); err != nil {
			b.log.Warnf("cmd %s: %v", c.Action, err)
		}

	case c.Action == "dvk_stop":
		id := 0
		if c.Value != "" {
			id = parseDVKID(c.Value, 1, 12)
			if id == 0 {
				b.log.Warnf("cmd dvk_stop: bad memory %q", c.Value)
				return
			}
		} else {
			id = activeID // stop whatever is currently playing/recording
		}
		if id == 0 {
			b.log.Warnf("cmd dvk_stop: no memory given and none active")
			return
		}
		if err := cmd.DVKStop(id); err != nil {
			b.log.Warnf("cmd dvk_stop: %v", err)
		}

	case c.Action == "set_band":
		// Native SmartSDR band-stacking: change the band on a panadapter and the
		// radio restores the last-used frequency/mode for that band. The result
		// is observed on the slice/pan status stream (/state stays freq-derived).
		bandLabel := strings.ToLower(strings.TrimSpace(c.Value))
		bandNum, ok := flexradio.BandNumberFor(bandLabel)
		if !ok {
			b.log.Warnf("cmd set_band: unknown/unsupported band %q", c.Value)
			return
		}
		b.mu.RLock()
		target, err := b.targetPanHandle()
		rx, tx, split := b.splitSlices()
		collapse := split && !b.cfg.AllowCrossBandSplit
		if err == nil && collapse {
			// Band change while split: slice A goes to the new band with the
			// TX flag, the split slice is removed (collapseSplit). So the band
			// change targets slice A's panadapter, not the TX slice's, but
			// only when that pan belongs to the target client.
			if h, ok := b.slicePanHandle(rx); ok && b.pans[h].ClientHandle == b.pans[target.pan].ClientHandle {
				target.pan = h
			}
		}
		b.mu.RUnlock()
		if err != nil {
			b.log.Warnf("cmd set_band %s: %v", bandLabel, err)
			return
		}
		if collapse {
			b.log.Infof("cmd set_band: split (rx slice %d, tx slice %d): collapsing split before the band change", rx, tx)
			b.collapseSplit(cmd, rx, tx)
		}
		handle := target.pan
		b.log.Infof("cmd set_band: band=%s (n=%d) pan=%s client=%s", bandLabel, bandNum, handle, target.client)
		// Arm the band-transition hold BEFORE the write: the radio read loop runs
		// on its own goroutine and may process the radio's first slice frame
		// (old frequency on the new pan) before this goroutine runs again. While
		// active, slice-derived band changes that do not match the target are
		// suppressed so antennaselect does not see the transient old frequency
		// as a tuning intent. The hold is released when the commanded panadapter
		// reports the requested band, or when the deadline expires (whichever
		// comes first); see releaseBandHold.
		hold := &bandTransition{target: bandLabel, pan: handle, deadline: time.Now().Add(bandTransitionHold)}
		b.mu.Lock()
		b.bandTx = hold
		b.mu.Unlock()
		if err := cmd.SetBand(handle, bandNum); err != nil {
			b.log.Warnf("cmd set_band: %v", err)
			b.mu.Lock()
			if b.bandTx == hold {
				b.bandTx = nil
			}
			b.mu.Unlock()
			return
		}

	case c.Action == "set_mode":
		// Mode change on the slice /state reports (TX slice, else active). The
		// operator picks the sideband (the console: LSB below 10 MHz, USB above);
		// the bridge only maps the canonical name to the firmware string.
		canonical := strings.ToLower(strings.TrimSpace(c.Value))
		wire, ok := sliceModeWire[canonical]
		if !ok {
			b.log.Warnf("cmd set_mode: unsupported mode %q", c.Value)
			return
		}
		b.mu.RLock()
		active, hasSlice := resolveActiveSlice(b.slices)
		b.mu.RUnlock()
		if !hasSlice {
			b.log.Warnf("cmd set_mode: no active slice tracked")
			return
		}
		b.log.Infof("cmd set_mode: mode=%s slice=%d", canonical, active.Index)
		if err := cmd.SetSliceMode(active.Index, wire); err != nil {
			b.log.Warnf("cmd set_mode: %v", err)
		}

	case c.Action == "set_freq":
		// Tune the receive slice CAT calls VFO A (rxInputSlice: the active slice,
		// slice A in split) so a logger following the radio follows the tune.
		// value is integer Hz inside the HF range; the caller sets the mode.
		hz, err := strconv.ParseInt(strings.TrimSpace(c.Value), 10, 64)
		if err != nil || hz < setFreqMinHz || hz > setFreqMaxHz {
			b.log.Warnf("cmd set_freq: unsupported frequency %q", c.Value)
			return
		}
		b.mu.RLock()
		target, hasSlice := rxInputSlice(b.slices)
		b.mu.RUnlock()
		if !hasSlice {
			b.log.Warnf("cmd set_freq: no active slice tracked")
			return
		}
		b.log.Infof("cmd set_freq: freq_hz=%d slice=%d", hz, target.Index)
		if err := cmd.TuneSlice(target.Index, hz); err != nil {
			b.log.Warnf("cmd set_freq: %v", err)
		}

	case c.Action == "select_rx":
		// Receive antenna of the slice being listened on (rxInputSlice: the
		// active slice, slice A in split) — the slice /state's rx_input reports,
		// so the console's toggle changes exactly what it shows. Receive path
		// only: txant, and with it the antenna-select/PA chain, is untouched.
		canonical := strings.ToLower(strings.TrimSpace(c.Value))
		wire, ok := rxInputWire[canonical]
		if !ok {
			b.log.Warnf("cmd select_rx: unsupported rx input %q", c.Value)
			return
		}
		b.mu.RLock()
		target, hasSlice := rxInputSlice(b.slices)
		b.mu.RUnlock()
		if !hasSlice {
			b.log.Warnf("cmd select_rx: no active slice tracked")
			return
		}
		// The slice's own ant_list is authoritative when known (e.g. no RX_A
		// on a slice whose receiver lacks it); an unreported list does not block.
		if len(target.AntList) > 0 && !containsPort(target.AntList, wire) {
			b.log.Warnf("cmd select_rx: %s not in slice %d ant_list %v", wire, target.Index, target.AntList)
			return
		}
		b.log.Infof("cmd select_rx: rx_input=%s slice=%d", canonical, target.Index)
		if err := cmd.SetSliceRxAnt(target.Index, wire); err != nil {
			b.log.Warnf("cmd select_rx: %v", err)
		}

	case c.Action == "set_nb":
		b.setSliceDSP(c.Action, c.Value, cmd.SetSliceNB)

	case c.Action == "set_nr":
		b.setSliceDSP(c.Action, c.Value, cmd.SetSliceNR)

	case c.Action == "set_mic_profile":
		// Native SmartSDR mic-profile load. The name is double-quoted on the
		// wire, so reject names containing quotes/control chars. If the tracked
		// mic-profile list is populated and the name isn't in it, drop as a
		// likely typo (an empty list — before the first `profile mic info`
		// response — does NOT block, since the list may simply not have arrived
		// yet).
		name := strings.TrimSpace(c.Value)
		if !validProfileName(name) {
			b.log.Warnf("cmd set_mic_profile: invalid name %q", c.Value)
			return
		}
		b.mu.RLock()
		_, known := b.micProfiles[name]
		listPopulated := len(b.micProfiles) > 0
		b.mu.RUnlock()
		if listPopulated && !known {
			b.log.Warnf("cmd set_mic_profile: %q is not a known mic profile", name)
			return
		}
		b.log.Infof("cmd set_mic_profile: %s", name)
		if err := cmd.SetMicProfile(name); err != nil {
			b.log.Warnf("cmd set_mic_profile: %v", err)
			return
		}
		// SmartSDR does not report the active mic profile, so track it
		// client-side as the name we just loaded (best-effort: assumes the load
		// succeeded; the known-name guard above makes a wrong load unlikely).
		b.mu.Lock()
		changed := b.state.micProfile != name
		if changed {
			b.state.micProfile = name
		}
		snap := b.state
		b.mu.Unlock()
		if changed {
			b.publishStateSnapshot(snap)
		}

	default:
		b.log.Warnf("cmd: unknown action %q", c.Action)
	}
}

// setSliceDSP runs set_nb / set_nr on the slice being listened on
// (rxInputSlice, as select_rx), so it changes exactly the nb/nr that /state
// reports. send is the Commander method of the function.
func (b *Bridge) setSliceDSP(action, value string, send func(slice int, on bool, level int) error) {
	on, level, ok := parseDSPValue(value)
	if !ok {
		b.log.Warnf("cmd %s: bad value %q (want on, off or an integer 0..100)", action, value)
		return
	}
	b.mu.RLock()
	target, hasSlice := rxInputSlice(b.slices)
	b.mu.RUnlock()
	if !hasSlice {
		b.log.Warnf("cmd %s: no active slice tracked", action)
		return
	}
	b.log.Infof("cmd %s: value=%s slice=%d", action, strings.TrimSpace(value), target.Index)
	if err := send(target.Index, on, level); err != nil {
		b.log.Warnf("cmd %s: %v", action, err)
	}
}

// parseDSPValue parses a set_nb / set_nr value. level is 0 when the command
// leaves the radio's stored level alone ("on", "off", "0").
func parseDSPValue(value string) (on bool, level int, ok bool) {
	v := strings.ToLower(strings.TrimSpace(value))
	switch v {
	case "on":
		return true, 0, true
	case "off":
		return false, 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 100 {
		return false, 0, false
	}
	return n > 0, n, true
}

// sliceModeWire maps the canonical modes set_mode accepts to SmartSDR's
// slice mode strings. Deliberately narrow: the console's SSB/CW toggle needs
// these three; data/AM/FM stay with the radio's own band-stacking.
var sliceModeWire = map[string]string{"cw": "CW", "usb": "USB", "lsb": "LSB"}

// rxInputWire maps the canonical rx_input names select_rx accepts (the
// lowercased ports /meta advertises as capabilities.rx_inputs) to SmartSDR's
// slice rxant port strings.
var rxInputWire = map[string]string{"ant1": "ANT1", "ant2": "ANT2", "rx_a": "RX_A"}

func containsPort(list []string, port string) bool {
	for _, p := range list {
		if p == port {
			return true
		}
	}
	return false
}

// panTarget is the panadapter set_band resolved to, with a description of its
// owning client for the log.
type panTarget struct {
	pan    string // pan stream-id handle
	client string // owning client for the log: `0x… station="…" program="…"`
}

// targetPanHandle resolves which panadapter a band change should target.
//
// Several SmartSDR GUI clients can be connected at once (SmartSDR for Windows
// on the shack PC and a Maestro), each with its own pans, and `sub pan all` /
// `sub slice all` show the bridge all of them. Changing the band on another
// client's pan makes the radio restore band-stack slices on it, and that client
// loses its slice. So the target is restricted to the pans of ONE client:
//
//  1. Pick the client: cfg.BandTargetStation matched (case-insensitive) on
//     station=, else on program=. With no target configured, the single client
//     that owns pans; two or more owners is ambiguous and an error.
//  2. Among that client's pans, prefer the pan of its TX slice, then of its
//     active slice (lowest index wins), then its lowest pan handle.
//
// There is no fallback to a pan of another client. Pans without client_handle
// (firmware that does not send it) are used only when they are the only pan.
// Must be called with b.mu (at least RLock) held.
func (b *Bridge) targetPanHandle() (panTarget, error) {
	if len(b.pans) == 0 {
		return panTarget{}, errors.New("no panadapter tracked (open a panadapter first)")
	}
	owners := make(map[string]struct{})
	for _, p := range b.pans {
		if p.ClientHandle != "" {
			owners[p.ClientHandle] = struct{}{}
		}
	}

	var owner string
	switch want := strings.TrimSpace(b.cfg.BandTargetStation); {
	case want != "":
		var err error
		if owner, err = b.findClient(want); err != nil {
			return panTarget{}, err
		}
		if _, ok := owners[owner]; !ok {
			return panTarget{}, fmt.Errorf("client %s (band_target_station %q) owns no panadapter", owner, want)
		}
	case len(owners) == 1:
		for h := range owners {
			owner = h
		}
	case len(owners) > 1:
		return panTarget{}, fmt.Errorf("%d SmartSDR clients own panadapters (%s); set band_target_station to pick one",
			len(owners), b.describeClients(owners))
	default:
		// No pan carries client_handle: ownership is unknown. One pan is safe.
		if len(b.pans) == 1 {
			for h := range b.pans {
				return panTarget{pan: h, client: "unknown"}, nil
			}
		}
		return panTarget{}, fmt.Errorf("%d panadapters without client_handle; cannot tell whose pan to change", len(b.pans))
	}

	desc := b.describeClients(map[string]struct{}{owner: {}})
	own := make(map[int]flexradio.SliceStatus)
	for i, s := range b.slices {
		if s.ClientHandle == owner {
			own[i] = s
		}
	}
	if s, ok := resolveActiveSlice(own); ok && s.PanHandle != "" {
		if p, tracked := b.pans[s.PanHandle]; tracked && p.ClientHandle == owner {
			return panTarget{pan: s.PanHandle, client: desc}, nil
		}
	}
	var lowest string
	for h, p := range b.pans {
		if p.ClientHandle == owner && (lowest == "" || h < lowest) {
			lowest = h
		}
	}
	return panTarget{pan: lowest, client: desc}, nil
}

// findClient returns the handle of the tracked client whose station= matches
// want (case-insensitive), else whose program= matches. More than one match at
// the same level is an error, as is no match. Must be called with b.mu held.
func (b *Bridge) findClient(want string) (string, error) {
	for _, field := range []func(flexradio.ClientStatus) string{
		func(c flexradio.ClientStatus) string { return c.Station },
		func(c flexradio.ClientStatus) string { return c.Program },
	} {
		var found []string
		for h, c := range b.clients {
			if strings.EqualFold(strings.TrimSpace(field(c)), want) {
				found = append(found, h)
			}
		}
		switch len(found) {
		case 1:
			return found[0], nil
		case 0:
			continue
		default:
			sort.Strings(found)
			return "", fmt.Errorf("band_target_station %q matches %d clients (%s)", want, len(found), strings.Join(found, ", "))
		}
	}
	return "", fmt.Errorf("band_target_station %q matches no connected SmartSDR client (%s)", want, b.describeClients(nil))
}

// describeClients renders the given client handles (all tracked clients when
// handles is nil) as `0x… station="…" program="…"`, sorted, for logs. Must be
// called with b.mu held.
func (b *Bridge) describeClients(handles map[string]struct{}) string {
	if handles == nil {
		handles = make(map[string]struct{}, len(b.clients))
		for h := range b.clients {
			handles[h] = struct{}{}
		}
	}
	if len(handles) == 0 {
		return "none tracked"
	}
	out := make([]string, 0, len(handles))
	for h := range handles {
		c := b.clients[h]
		out = append(out, fmt.Sprintf("%s station=%q program=%q", h, c.Station, c.Program))
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

// splitSlices returns slice A (rx) and the TX slice (tx) when the radio is in
// split (same predicate as updateActiveSliceState). Must be called with b.mu
// (at least RLock) held.
func (b *Bridge) splitSlices() (rx, tx int, split bool) {
	active, ok := resolveActiveSlice(b.slices)
	if !ok || !active.TX {
		return 0, 0, false
	}
	r, ok := resolveRxSlice(b.slices)
	if !ok || r.Index == active.Index {
		return 0, 0, false
	}
	return r.Index, active.Index, true
}

// slicePanHandle returns the tracked panadapter slice idx sits on. Must be
// called with b.mu (at least RLock) held.
func (b *Bridge) slicePanHandle(idx int) (string, bool) {
	s, ok := b.slices[idx]
	if !ok || s.PanHandle == "" {
		return "", false
	}
	if _, tracked := b.pans[s.PanHandle]; !tracked {
		return "", false
	}
	return s.PanHandle, true
}

// parseDVKID parses a DVK memory id string, returning 0 if it is empty or out
// of [min,max]. Used for both the value form ("3") and the per-memory action
// suffix form (dvk_play_3).
func parseDVKID(s string, min, max int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < min || n > max {
		return 0
	}
	return n
}

// isVoiceMode reports whether a canonical mode can carry voice (DVK is live
// only in voice modes; CW and data are refused by the radio). The bridge
// stays dumb — this is advisory only; the radio is authoritative.
func isVoiceMode(canonical string) bool {
	switch canonical {
	case "usb", "lsb", "am", "fm":
		return true
	}
	return false
}

// validProfileName reports whether s is an acceptable mic-profile name to send
// on the wire. The bridge wraps the name in double quotes (`profile mic load
// "<name>"`), so embedded quotes/backslashes and control characters are
// rejected to keep the wire command well-formed and avoid injection. Empty and
// over-long names are rejected too.
func validProfileName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if r == '"' || r == '\\' || r < 0x20 {
			return false
		}
	}
	return true
}

// ------------------------------------------------------------------
// Publishing helpers
// ------------------------------------------------------------------

// publishStateSnapshot marshals the current state to JSON and publishes it
// to the retained state topic.
func (b *Bridge) publishStateSnapshot(st radioState) {
	tx := "rx"
	if st.txing {
		tx = "tx"
	}
	nb, nbLevel := dspPtrs(st.nb)
	nr, nrLevel := dspPtrs(st.nr)
	p := statePayload{
		TS:           time.Now().UTC().Format(time.RFC3339),
		FreqHz:       st.freqHz,
		Band:         st.band,
		Mode:         st.mode,
		TX:           tx,
		Tuning:       st.tuning,
		Drive:        st.drive,
		DeviceOnline: st.deviceOnline,
		DVKStatus:    st.dvkStatus,
		DVKID:        st.dvkID,
		DVKMemories:  st.dvkMemories,
		MicProfile:   st.micProfile,
		MicProfiles:  st.micProfileList,
		Split:        st.split,
		RxFreqHz:     st.rxFreqHz,
		RxBand:       st.rxBand,
		CrossBand:    st.crossBand,
		RxInput:      st.rxInput,
		NB:           nb,
		NBLevel:      nbLevel,
		NR:           nr,
		NRLevel:      nrLevel,
		RFPowerW:     st.rfPower.ptr(),
		TunePowerW:   st.tunePower.ptr(),
		MaxPowerW:    st.maxPowerLevel.ptr(),
		RFLimitW:     st.rfPowerLimit.ptr(),
	}
	data, err := json.Marshal(p)
	if err != nil {
		b.log.Errorf("marshal state: %v", err)
		return
	}
	_ = b.pub.Publish(b.stateTopic(), true, data)
}

// dspPtrs returns the /state form of a DSP setting: nil for a value the radio
// has not reported, so the field is left out.
func dspPtrs(d flexradio.DSPSetting) (on *bool, level *int) {
	if d.OnKnown {
		on = &d.On
	}
	if d.LevelKnown {
		level = &d.Level
	}
	return on, level
}

// publishMeta publishes the retained birth-certificate topic with device
// identity and capabilities. Called once per connect cycle from SetDevice.
func (b *Bridge) publishMeta() {
	b.mu.RLock()
	d := b.device
	loc := b.cfg.Location
	b.mu.RUnlock()

	if d.Serial == "" {
		return
	}

	// Capabilities are static knowledge for the FLEX-8400.
	p := metaPayload{
		Schema: "1.0",
		Role:   "radio",
		Device: metaDevice{
			Model:    d.Model,
			Serial:   d.Serial,
			Firmware: d.Firmware,
		},
		Link:     "ethernet",
		Location: loc,
		Capabilities: metaCapabilities{
			Bands:      []string{"160m", "80m", "60m", "40m", "30m", "20m", "17m", "15m", "12m", "10m", "6m"},
			Modes:      []string{"cw", "usb", "lsb", "am", "fm", "data"},
			Receivers:  1,
			Diversity:  false,
			AmpKey:     true,
			Tune:       true,
			BiasT:      false,
			RxInputs:   []string{"ant1", "ant2", "rx_a"},
			TxOutputs:  []string{"ant1", "ant2"},
			MaxPowerW:  100,
			PowerLimit: b.cfg.PowerLimitMechanism,
		},
		// Consumer-neutral field surface (model §3.1). Radio tuning state is
		// read-only except band and mic_profile, which are writable setpoints
		// (set_band → native band-stacking; set_mic_profile → native profile mic
		// load); every other field renders as a sensor/binary_sensor. The enum
		// options resolve via options_ref against the capabilities above
		// (bands/modes). The dynamic mic-profile list lives on /state
		// (mic_profiles) only — expose.fields has no array type, so it is not
		// declared here. HA-specific rendering lives in hadiscovery, not here.
		Expose: &metaExpose{
			Device: metaExposeDevice{
				Name:         d.Name,
				Model:        d.Model,
				Manufacturer: "FlexRadio Systems",
				SWVersion:    d.Firmware,
				Area:         loc,
			},
			Fields: []metaExposeField{
				{Key: "device_online", Name: "Device online", Type: "boolean"},
				{Key: "freq_hz", Name: "Frequency", Type: "number", Unit: "Hz", Class: "frequency", StateClass: "measurement"},
				{Key: "band", Name: "Band", Type: "enum", OptionsRef: "bands", Writable: true,
					Command: &metaCommand{Action: "set_band", ValueKey: "value", ValueType: "string"}},
				{Key: "mode", Name: "Mode", Type: "enum", OptionsRef: "modes"},
				{Key: "drive", Name: "Drive", Type: "number", Unit: "%"},
				{Key: "tx", Name: "Transmitting", Type: "boolean", On: "tx", Off: "rx"},
				{Key: "tuning", Name: "Tuning", Type: "boolean"},
				{Key: "dvk_status", Name: "DVK Status", Type: "string"},
				{Key: "dvk_id", Name: "DVK Memory", Type: "number"},
				{Key: "mic_profile", Name: "Mic Profile", Type: "string", Writable: true,
					Command: &metaCommand{Action: "set_mic_profile", ValueKey: "value", ValueType: "string"}},
				// Split operation: /state follows the TX slice; slice A (VFO A)
				// is published alongside so a cross-band split is visible.
				{Key: "split", Name: "Split", Type: "boolean"},
				{Key: "rx_freq_hz", Name: "Split RX frequency", Type: "number", Unit: "Hz", Class: "frequency", StateClass: "measurement"},
				{Key: "rx_band", Name: "Split RX band", Type: "enum", OptionsRef: "bands"},
				{Key: "cross_band", Name: "Split cross-band", Type: "boolean"},
				// Receive antenna of the slice being listened on (slice A in split).
				{Key: "rx_input", Name: "RX antenna", Type: "enum", OptionsRef: "rx_inputs", Writable: true,
					Command: &metaCommand{Action: "select_rx", ValueKey: "value", ValueType: "string"}},
				// Read-only on purpose: tx-guard is the single writer of the
				// ceiling, and a writable number would become a retained HA write.
				{Key: "rf_power_w", Name: "RF Power", Type: "number", Unit: "W", Class: "power"},
				{Key: "rf_power_limit_w", Name: "RF Power Limit", Type: "number", Unit: "W", Class: "power"},
			},
			Actions: dvkExposeActions(),
		},
	}
	data, err := json.Marshal(p)
	if err != nil {
		b.log.Errorf("marshal meta: %v", err)
		return
	}
	_ = b.pub.Publish(b.metaTopic(), true, data)
}

// PublishDiscovery emits HA discovery for all radio entities. Safe to call
// repeatedly; only emits once per connect cycle.
func (b *Bridge) PublishDiscovery() {
	b.mu.Lock()
	if b.discoDone || b.device.Serial == "" {
		b.mu.Unlock()
		return
	}
	b.discoDone = true
	d := b.device
	b.mu.Unlock()

	nodeID := ha.NodeID(d.Serial)
	st := b.stateTopic()
	avail := b.cfg.AvailTopic

	entities := []struct {
		name, objectID, template, unit string
		binary                         bool
		onPayload, offPayload          string
	}{
		{
			name: "Frequency", objectID: "frequency",
			template: "{{ value_json.freq_hz }}", unit: "Hz",
		},
		{
			name: "Band", objectID: "band",
			template: "{{ value_json.band }}", unit: "",
		},
		{
			name: "Mode", objectID: "mode",
			template: "{{ value_json.mode }}", unit: "",
		},
		{
			name: "Drive", objectID: "drive",
			template: "{{ value_json.drive }}", unit: "%",
		},
		{
			name: "Transmitting", objectID: "transmitting", binary: true,
			template: "{{ value_json.tx }}", onPayload: "tx", offPayload: "rx",
		},
		{
			name: "Tuning", objectID: "tuning", binary: true,
			template: "{{ value_json.tuning | lower }}", onPayload: "true", offPayload: "false",
		},
		{
			name: "Device online", objectID: "device_online", binary: true,
			template: "{{ value_json.device_online }}", onPayload: "true", offPayload: "false",
		},
	}

	for _, e := range entities {
		var cfg ha.DiscoveryConfig
		var comp string
		if e.binary {
			cfg, comp = ha.BinaryEntity(e.name, e.objectID, st, e.onPayload, e.offPayload, e.template, d, avail)
		} else {
			cfg, comp = ha.StatusEntity(e.name, e.objectID, st, e.unit, e.template, d, avail)
		}
		topic := ha.ConfigTopic(b.cfg.DiscoveryPrefix, comp, nodeID, e.objectID)
		_ = publishDiscovery(b.pub, topic, cfg)
	}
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

// ------------------------------------------------------------------
// Internal helpers (free functions)
// ------------------------------------------------------------------

func joinArgsFields(f flexradio.Frame) string {
	return f.TopicArgs + " " + fieldsString(f)
}

func fieldsString(f flexradio.Frame) string {
	out := ""
	for k, v := range f.Fields {
		if out != "" {
			out += " "
		}
		out += k + "=" + v
	}
	return out
}

// dvkExposeActions builds the expose action surface for the DVK trigger: one
// action per memory (dvk_play_1 .. dvk_play_12) plus dvk_stop. Each play action
// is action-only — pressing it publishes {"action":"dvk_play_<N>"} — so a
// consumer (hadiscovery → HA button) needs no value injection. dvk_stop with
// no value stops the currently-active memory (resolved by the bridge from
// /state at dispatch time).
func dvkExposeActions() []metaExposeAction {
	acts := make([]metaExposeAction, 0, 13)
	for n := 1; n <= 12; n++ {
		key := "dvk_play_" + strconv.Itoa(n)
		acts = append(acts, metaExposeAction{
			Key:     key,
			Name:    "DVK Play " + strconv.Itoa(n),
			Command: &metaCommand{Action: key},
		})
	}
	acts = append(acts, metaExposeAction{
		Key:     "dvk_stop",
		Name:    "DVK Stop",
		Command: &metaCommand{Action: "dvk_stop"},
	})
	return acts
}
