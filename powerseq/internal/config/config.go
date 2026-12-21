// Package config holds runtime configuration for powerseq, the station
// startup/shutdown sequencer (integration model `sequencer` role, logic slot
// `muehle/hf/power-seq`). This package defines the configuration shape, defaults
// and loading (TOML file + flags + env overrides for the [mqtt] section).
//
// The startup/shutdown sequence is CONFIG-DRIVEN: it is a pair of ordered step
// lists ([[startup]] / [[shutdown]], plus the optional idle [[standby]] /
// [[wake]] / [[idle_shutdown]]) in this config, not hard-coded in Go. Each
// step is one of five kinds — emit a retained /cmd, wait for N slots' /status,
// wait for a slot's /state field, a fixed delay, or a Wake-on-LAN packet. The sequencer resolves the
// site-relative slot addresses to absolute ones (model §7.1 is the default
// sequence shipped in config.example.toml).
package config

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is the top-level configuration.
type Config struct {
	// Host is the compute node the sequencer runs on (model §3, §8.1 item 5),
	// published in /meta. Defaults to "scmino".
	Host string `toml:"host"`
	// Location is a physical label published in /meta.
	Location string `toml:"location"`
	// StateFile is where the sequencer phase is persisted across restarts
	// (atomic tmp + rename; deploy.sh's unit has StateDirectory=powerseq).
	// Default DefaultStateFile; "" disables it (every start is then idle).
	StateFile string `toml:"state_file"`
	// MQTT holds broker connection settings and the sequencer's own slot address.
	MQTT MQTTConfig `toml:"mqtt"`
	// Timing holds the startup/shutdown cadence (delays + timeouts).
	Timing TimingConfig `toml:"timing"`
	// Startup is the ordered startup sequence (model §7.1). Run on `start`.
	Startup []Step `toml:"startup"`
	// Shutdown is the ordered shutdown sequence (reverse of startup, with
	// staggers for inrush). Run on `stop`.
	Shutdown []Step `toml:"shutdown"`
	// Standby is the ordered idle power-down sequence (optional). Run from
	// phase=running when the station has been idle (see Idle).
	Standby []Step `toml:"standby"`
	// Wake is the ordered revive sequence (optional, required with Standby).
	// Run from phase=standby on activity or on `start`.
	Wake []Step `toml:"wake"`
	// IdleShutdown is the ordered full power-down run from phase=standby once
	// the station has been idle for Idle.ShutdownMinutes (optional, requires
	// Standby/Wake). Ends in phase=idle; only a `start` revives the station.
	IdleShutdown []Step `toml:"idle_shutdown"`
	// AutoStart is the optional auto_start chain: it brings the station from
	// any power state to a running 75auto session on bwpc. Run after the
	// startup list (from idle) or the wake list (from standby). Consecutive
	// steps may share a name: the name is the progress row the page shows.
	AutoStart []Step `toml:"auto_start"`
	// Idle configures when the station counts as idle (standby trigger) and
	// what counts as activity (wake trigger). Only used with Standby/Wake.
	Idle IdleConfig `toml:"idle"`
	// Log controls logging verbosity.
	Log LogConfig `toml:"log"`
}

// MQTTConfig holds broker connection settings and the sequencer's own address.
type MQTTConfig struct {
	Broker   string `toml:"broker"`
	ClientID string `toml:"client_id"`
	User     string `toml:"user"`
	Password string `toml:"password"`
	Site     string `toml:"site"`    // e.g. "muehle"
	Station  string `toml:"station"` // e.g. "hf"
	Slot     string `toml:"slot"`    // e.g. "power-seq"

	// AntModeSlot is the antenna-mode logic slot (same site/station) whose
	// retained /state power_hold suspends the idle logic (operator start/stop
	// still work). antmode holds while it borrows the antenna power to park
	// the HF beam, for the whole maintenance mode, and in storm until the park
	// is parked or failed. Empty disables it. With no
	// retained ant-mode state there is no hold, so the default is safe before
	// antmode is deployed. Read only with idle standby configured.
	AntModeSlot string `toml:"ant_mode_slot"`

	// AutoOpSlot is the 75auto slot (same site/station). A live session
	// (session.source live) in connecting or running with a beat younger than
	// AutoOpBeatS holds the standby and idle shutdown, wakes the station from
	// standby, refuses an auto_start, and its start edge puts the PA (PASlot)
	// in standby once. Empty disables all of these.
	AutoOpSlot string `toml:"auto_op_slot"`
	// PASlot is the PA slot (same site/station) that gets set_mode standby
	// when a 75auto session starts. Empty disables the standby.
	PASlot string `toml:"pa_slot"`
	// AutoOpBeatS is how old (seconds) the last 75auto /beat or /state may be
	// for its session to count as active. 75auto beats every 2 s in a session.
	AutoOpBeatS int `toml:"auto_op_beat_s"`
}

// TimingConfig holds the sequencer cadence. Times are in seconds for TOML
// readability; the sequencer converts to time.Duration.
type TimingConfig struct {
	// NetworkDelayS is the pause referenced by delay steps with duration =
	// "network". ~30 s — let the network (broker, the Shelies' WiFi) come up.
	NetworkDelayS int `toml:"network_delay_s"`
	// StepTimeoutS is the DEFAULT deadline for every wait step (overridden by a
	// step's timeout_s). Max wait for a liveness confirmation before the step
	// (and the sequence) faults. Generous: a slow-booting device.
	StepTimeoutS int `toml:"step_timeout_s"`
	// ShutdownStaggerS is the pause referenced by delay steps with duration =
	// "stagger" — between shutdown steps for inrush control.
	ShutdownStaggerS int `toml:"shutdown_stagger_s"`
	// PollIntervalMs is how often the runner re-checks a wait condition.
	PollIntervalMs int `toml:"poll_interval_ms"`
	// DefaultHoldMs is the default hold (debounce) window for a wait step that
	// omits hold_ms — the condition must hold continuously this long. 0 = the
	// condition passes as soon as it is true (edge-triggered).
	DefaultHoldMs int `toml:"default_hold_ms"`
}

// DefaultSettleSeconds is the watch settle window when [idle] settle_s is unset.
const DefaultSettleSeconds = 30

// IdleConfig configures the standby/wake triggers.
//
// The station is idle when the activity slot's /state.activity is "inactive"
// AND no watch moved within TimeoutMinutes AND phase=running has lasted at
// least TimeoutMinutes. It wakes when the activity slot reports a
// last_activity newer than the standby entry, or a watch moves.
type IdleConfig struct {
	// ActivitySlot is the site-relative slot whose /state carries
	// activity ("active"|"inactive") and last_activity (RFC3339), e.g.
	// "hf/antenna-select".
	ActivitySlot string `toml:"activity_slot"`
	// TimeoutMinutes is the quiet window for the watches and the minimum time
	// in phase=running before standby (no standby right after a start/wake).
	TimeoutMinutes int `toml:"timeout_minutes"`
	// ShutdownMinutes is the idle time (since the last activity) after which a
	// station in standby runs [[idle_shutdown]]. 0 = never (stay in standby).
	// Must exceed TimeoutMinutes.
	ShutdownMinutes int `toml:"shutdown_minutes"`
	// SettleSeconds is how long after every phase change a watch change is
	// not activity (it re-baselines the watch): the sequencer's own power
	// steps move readbacks, e.g. the UHF rotator position when the antenna
	// supply goes off. 0 or unset = DefaultSettleSeconds.
	SettleSeconds int `toml:"settle_s"`
	// Watches are extra activity sources: a change of the /state field counts
	// as activity (e.g. UHF radio frequency, UHF rotator position).
	Watches []Watch `toml:"watch"`
}

// Watch is one extra activity source.
type Watch struct {
	Slot  string `toml:"slot"`
	Field string `toml:"field"`
	// MinDelta is the numeric deadband: a numeric change smaller than this
	// (from the last counted value) is not activity. 0 = any change counts.
	MinDelta float64 `toml:"min_delta"`
}

// LogConfig controls logging verbosity.
type LogConfig struct {
	Level string `toml:"level"`
}

// Step is one step in the startup or shutdown sequence. The `kind` field is the
// discriminator; which other fields are required depends on it (validated in
// Validate). Slot addresses are site-relative (e.g. "power/master",
// "hf/switch"); the sequencer resolves them to <site>/<slot>.
//
//	kind = "cmd"          emit a retained /cmd.          slot, action, value [, retain]
//	kind = "wait_status"  wait for N slots' /status.     slots [, state] [, hold_ms] [, timeout_s]
//	kind = "wait_state"   wait for a slot's /state field. slot, field, value [, fresh] [, fail_value] [, hold_ms] [, timeout_s]
//	kind = "delay"        sleep a fixed duration.        duration_s | duration("network"|"stagger")
//	kind = "wol"          send a Wake-on-LAN packet.     mac [, broadcast] [, poke]
//
// Every kind takes the optional skip_if_state = { slot, field, value }: the
// step is skipped when that slot is live (/status online, device_online not
// false) and its /state field equals value. wait_state also takes below (the
// field is a number below this, instead of value) and absent_ok (no live
// /state or no field passes the step: the check is skipped, not failed).
//
// value is ALWAYS a TOML string: the stationa /cmd value-key convention carries
// the argument under `value` as a string (model value_type is string|int|float,
// NO bool), matching the live wire format (set_power on/off, set_trx on/off).
type Step struct {
	Name string `toml:"name"`
	Kind string `toml:"kind"`

	// cmd
	Slot   string `toml:"slot"`
	Action string `toml:"action"`
	Value  string `toml:"value"`
	Retain *bool  `toml:"retain"`

	// wait_status
	Slots []string `toml:"slots"`
	State string   `toml:"state"`

	// wait_state
	Field string `toml:"field"`
	// Fresh: value/fail_value count only after a /state received after the
	// step started (or the cmd to the same slot right before it) showed a
	// non-terminal value, e.g. "starting".
	Fresh bool `toml:"fresh"`
	// FailValue: the field taking this value fails the step at once.
	FailValue string `toml:"fail_value"`

	// Below: the field is a number below this (replaces value).
	Below *float64 `toml:"below"`
	// AbsentOK: a slot that is not live, or a /state without the field,
	// passes the step (with a warning) instead of waiting for the timeout.
	AbsentOK bool `toml:"absent_ok"`

	// waits (wait_status + wait_state)
	HoldMs   *int `toml:"hold_ms"`
	TimeoutS *int `toml:"timeout_s"`

	// any kind: skip the step when this slot is live and its field = value.
	SkipIfState *StateCond `toml:"skip_if_state"`

	// delay
	DurationS *int   `toml:"duration_s"`
	Duration  string `toml:"duration"`

	// wol
	MAC       string `toml:"mac"`
	Broadcast string `toml:"broadcast"` // host:port, default 255.255.255.255:9
	Poke      string `toml:"poke"`      // optional host:port, one TCP connect after the packet
}

// StateCond is a /state field condition on a site-relative slot.
type StateCond struct {
	Slot  string `toml:"slot"`
	Field string `toml:"field"`
	Value string `toml:"value"`
}

// The valid step kinds.
const (
	KindCmd        = "cmd"
	KindWaitStatus = "wait_status"
	KindWaitState  = "wait_state"
	KindDelay      = "delay"
	KindWOL        = "wol"
)

// DefaultStateFile is the state file path when state_file is not set (inside
// the unit's StateDirectory=powerseq).
const DefaultStateFile = "/var/lib/powerseq/state.json"

// Defaults returns a Config with sensible default values. The sequence itself
// has NO built-in default — it must be supplied in config (the
// config.example.toml ships the model §7.1 sequence). Only the transport,
// timing, and logging defaults are baked in.
func Defaults() Config {
	return Config{
		Host:      "scmino",
		Location:  "bauwagen",
		StateFile: DefaultStateFile,
		MQTT: MQTTConfig{
			Broker:      "tcp://127.0.0.1:1883",
			ClientID:    "",
			User:        "hf",
			Site:        "muehle",
			Station:     "hf",
			Slot:        "power-seq",
			AntModeSlot: "ant-mode",
			AutoOpSlot:  "auto-op",
			PASlot:      "pa",
			AutoOpBeatS: 30,
		},
		Timing: TimingConfig{
			NetworkDelayS:    30,
			StepTimeoutS:     120,
			ShutdownStaggerS: 2,
			PollIntervalMs:   200,
			DefaultHoldMs:    0,
		},
		Log: LogConfig{Level: "info"},
	}
}

// Flags describes the command-line flags powerseq understands.
type Flags struct {
	ConfigPath string
	LogLevel   string
	// Check loads + validates the config and exits (deploy.sh runs it on a
	// migrated config before restarting the service).
	Check bool
}

// RegisterFlags wires powerseq's flags onto fs.
func RegisterFlags(fs *flag.FlagSet) *Flags {
	var f Flags
	fs.StringVar(&f.ConfigPath, "config", "/etc/powerseq/config.toml", "path to config file")
	fs.StringVar(&f.LogLevel, "log.level", "", "log level (debug|info|warn|error); overrides config")
	fs.BoolVar(&f.Check, "check", false, "validate the config file and exit (0 = valid)")
	return &f
}

// Load reads the TOML config file (if present), applies defaults and env
// overrides, and applies flag overrides. An empty/missing DEFAULT-path file is
// not an error: defaults are used. An explicitly-given path that is missing or
// malformed is fatal (handled by the caller via the returned error).
func Load(f *Flags) (Config, error) {
	cfg := Defaults()

	if data, err := os.ReadFile(f.ConfigPath); err == nil {
		if _, err := toml.Decode(string(data), &cfg); err != nil {
			return Config{}, fmt.Errorf("decode %s: %w", f.ConfigPath, err)
		}
	} else if !os.IsNotExist(err) {
		return Config{}, fmt.Errorf("read %s: %w", f.ConfigPath, err)
	}

	applyEnv(&cfg)

	if f.LogLevel != "" {
		cfg.Log.Level = strings.ToLower(f.LogLevel)
	}
	if cfg.Log.Level == "" {
		cfg.Log.Level = "info"
	}
	if cfg.Host == "" {
		cfg.Host = "scmino"
	}
	if cfg.Timing.NetworkDelayS < 0 {
		cfg.Timing.NetworkDelayS = 30
	}
	if cfg.Timing.StepTimeoutS <= 0 {
		cfg.Timing.StepTimeoutS = 120
	}
	if cfg.Timing.ShutdownStaggerS < 0 {
		cfg.Timing.ShutdownStaggerS = 2
	}
	if cfg.Timing.PollIntervalMs <= 0 {
		cfg.Timing.PollIntervalMs = 200
	}
	if cfg.Timing.DefaultHoldMs < 0 {
		cfg.Timing.DefaultHoldMs = 0
	}
	if cfg.Idle.TimeoutMinutes == 0 {
		cfg.Idle.TimeoutMinutes = 30
	}

	return cfg, nil
}

// Validate checks that the config is usable. The sequencer's own address
// (site/station/slot) is mandatory (model §2/§8.1), and both step lists must be
// present and well-formed (fail fast at load, never at runtime).
func (c Config) Validate() error {
	if c.MQTT.Site == "" {
		return fmt.Errorf("mqtt site must be configured for station-model addressing")
	}
	if c.MQTT.Station == "" || c.MQTT.Slot == "" {
		return fmt.Errorf("mqtt station and slot must be set (the sequencer's own address)")
	}
	if c.MQTT.Broker == "" {
		return fmt.Errorf("mqtt broker must be configured")
	}
	if strings.ContainsAny(c.MQTT.AntModeSlot, "/+#") {
		return fmt.Errorf("mqtt ant_mode_slot must be a slot name in the own station (got %q)", c.MQTT.AntModeSlot)
	}
	if strings.ContainsAny(c.MQTT.AutoOpSlot, "/+#") {
		return fmt.Errorf("mqtt auto_op_slot must be a slot name in the own station (got %q)", c.MQTT.AutoOpSlot)
	}
	if strings.ContainsAny(c.MQTT.PASlot, "/+#") {
		return fmt.Errorf("mqtt pa_slot must be a slot name in the own station (got %q)", c.MQTT.PASlot)
	}
	if c.MQTT.AutoOpBeatS <= 0 {
		return fmt.Errorf("mqtt auto_op_beat_s must be > 0 (got %d)", c.MQTT.AutoOpBeatS)
	}
	if c.StateFile != "" && !filepath.IsAbs(c.StateFile) {
		return fmt.Errorf("state_file must be an absolute path or \"\" (got %q)", c.StateFile)
	}
	if err := validateSteps("startup", c.Startup, c.Timing); err != nil {
		return err
	}
	if err := validateSteps("shutdown", c.Shutdown, c.Timing); err != nil {
		return err
	}
	if len(c.AutoStart) > 0 {
		if err := validateStepList("auto_start", c.AutoStart, true, c.Timing); err != nil {
			return err
		}
	}
	// Standby and wake come as a pair: a station that can power down on idle
	// must also be able to revive.
	if (len(c.Standby) == 0) != (len(c.Wake) == 0) {
		return fmt.Errorf("[[standby]] and [[wake]] must both be present or both absent")
	}
	if len(c.Standby) > 0 {
		if err := validateSteps("standby", c.Standby, c.Timing); err != nil {
			return err
		}
		if err := validateSteps("wake", c.Wake, c.Timing); err != nil {
			return err
		}
		if c.Idle.ActivitySlot == "" {
			return fmt.Errorf("[idle] activity_slot is required with [[standby]]/[[wake]]")
		}
		if c.Idle.TimeoutMinutes <= 0 {
			return fmt.Errorf("[idle] timeout_minutes must be > 0 (got %d)", c.Idle.TimeoutMinutes)
		}
		for i, w := range c.Idle.Watches {
			if w.Slot == "" || w.Field == "" {
				return fmt.Errorf("idle.watch[%d]: slot and field are required", i)
			}
			if w.MinDelta < 0 {
				return fmt.Errorf("idle.watch[%d]: min_delta must be >= 0", i)
			}
		}
	}
	if c.Idle.SettleSeconds < 0 {
		return fmt.Errorf("[idle] settle_s must be >= 0 (got %d; 0 = default %d)", c.Idle.SettleSeconds, DefaultSettleSeconds)
	}
	if c.Idle.ShutdownMinutes < 0 {
		return fmt.Errorf("[idle] shutdown_minutes must be >= 0 (got %d; 0 = off)", c.Idle.ShutdownMinutes)
	}
	if (c.Idle.ShutdownMinutes > 0) != (len(c.IdleShutdown) > 0) {
		return fmt.Errorf("[idle] shutdown_minutes > 0 and [[idle_shutdown]] must both be present or both absent")
	}
	if c.Idle.ShutdownMinutes > 0 {
		if len(c.Standby) == 0 {
			return fmt.Errorf("[[idle_shutdown]] requires [[standby]]/[[wake]] (it runs from standby)")
		}
		if c.Idle.ShutdownMinutes <= c.Idle.TimeoutMinutes {
			return fmt.Errorf("[idle] shutdown_minutes (%d) must be > timeout_minutes (%d)", c.Idle.ShutdownMinutes, c.Idle.TimeoutMinutes)
		}
		if err := validateSteps("idle_shutdown", c.IdleShutdown, c.Timing); err != nil {
			return err
		}
	}
	return nil
}

func validateSteps(list string, steps []Step, t TimingConfig) error {
	return validateStepList(list, steps, false, t)
}

// validateWait checks the hold and timeout of a wait step. A negative hold_ms
// would turn the debounce into an edge trigger (the wait-pc-off hold guards
// the PC mains cut), and a hold that is not shorter than the step timeout can
// never pass (the deadline is checked before the condition). An unset hold_ms
// or timeout_s uses the [timing] default.
func validateWait(prefix string, st Step, t TimingConfig) error {
	if st.TimeoutS != nil && *st.TimeoutS <= 0 {
		return fmt.Errorf("%s (%q): timeout_s must be > 0 (got %d; nil means use the default)", prefix, st.Name, *st.TimeoutS)
	}
	if st.HoldMs != nil && *st.HoldMs < 0 {
		return fmt.Errorf("%s (%q): hold_ms must be >= 0 (got %d; 0 = edge-triggered)", prefix, st.Name, *st.HoldMs)
	}
	holdMs := t.DefaultHoldMs
	if st.HoldMs != nil {
		holdMs = *st.HoldMs
	}
	timeoutS := t.StepTimeoutS
	if st.TimeoutS != nil {
		timeoutS = *st.TimeoutS
	}
	if timeoutS > 0 && int64(holdMs) >= int64(timeoutS)*1000 {
		return fmt.Errorf("%s (%q): hold_ms (%d) must be shorter than the step timeout (%d s; timeout_s or [timing] step_timeout_s), or the wait can never pass", prefix, st.Name, holdMs, timeoutS)
	}
	return nil
}

// validateStepList checks one step list. rowNames allows consecutive steps to
// share a name ([[auto_start]]: the name is a progress row of several steps);
// a name may still not come back after another one.
func validateStepList(list string, steps []Step, rowNames bool, t TimingConfig) error {
	if len(steps) == 0 {
		return fmt.Errorf("at least one [[%s]] step is required (the sequence is config-driven)", list)
	}
	seen := map[string]bool{}
	for i, st := range steps {
		prefix := fmt.Sprintf("%s[%d]", list, i)
		if st.Name == "" {
			return fmt.Errorf("%s: step name is required", prefix)
		}
		repeat := rowNames && i > 0 && steps[i-1].Name == st.Name
		if seen[st.Name] && !repeat {
			return fmt.Errorf("%s: duplicate step name %q (names must be unique within %s)", prefix, st.Name, list)
		}
		seen[st.Name] = true
		if c := st.SkipIfState; c != nil && (c.Slot == "" || c.Field == "" || c.Value == "") {
			return fmt.Errorf("%s (%q): skip_if_state requires slot, field, value (an empty value would match an absent field)", prefix, st.Name)
		}
		if st.Kind != KindWaitState && (st.Below != nil || st.AbsentOK) {
			return fmt.Errorf("%s (%q): below and absent_ok are wait_state options", prefix, st.Name)
		}
		switch st.Kind {
		case KindCmd:
			if st.Slot == "" || st.Action == "" || st.Value == "" {
				return fmt.Errorf("%s (%q): cmd step requires slot, action, value", prefix, st.Name)
			}
		case KindWaitStatus:
			if len(st.Slots) == 0 {
				return fmt.Errorf("%s (%q): wait_status step requires slots", prefix, st.Name)
			}
			for _, sl := range st.Slots {
				if sl == "" {
					return fmt.Errorf("%s (%q): wait_status slots must not be empty (a stray \"\" entry makes the AND unpassable)", prefix, st.Name)
				}
			}
			if st.State != "" && st.State != "online" && st.State != "offline" {
				return fmt.Errorf("%s (%q): wait_status state must be online|offline, got %q", prefix, st.Name, st.State)
			}
			if err := validateWait(prefix, st, t); err != nil {
				return err
			}
		case KindWaitState:
			// value may be "" — waiting for a field to clear (become absent/nil)
			// is legitimate and the runtime supports it (absent → "" matches "").
			if st.Slot == "" || st.Field == "" {
				return fmt.Errorf("%s (%q): wait_state step requires slot, field (value may be empty to wait for clear)", prefix, st.Name)
			}
			if st.Below != nil && (st.Value != "" || st.FailValue != "" || st.Fresh) {
				return fmt.Errorf("%s (%q): below replaces value; it does not combine with value, fail_value or fresh", prefix, st.Name)
			}
			if st.AbsentOK && st.Fresh {
				return fmt.Errorf("%s (%q): absent_ok does not combine with fresh", prefix, st.Name)
			}
			if err := validateWait(prefix, st, t); err != nil {
				return err
			}
		case KindDelay:
			hasS := st.DurationS != nil
			hasSym := st.Duration != ""
			if hasS == hasSym { // exactly one required
				return fmt.Errorf("%s (%q): delay step requires exactly one of duration_s or duration", prefix, st.Name)
			}
			if hasS && *st.DurationS <= 0 {
				return fmt.Errorf("%s (%q): duration_s must be > 0 (got %d; a non-positive delay silently skips)", prefix, st.Name, *st.DurationS)
			}
			if hasSym && st.Duration != "network" && st.Duration != "stagger" {
				return fmt.Errorf("%s (%q): delay duration must be \"network\"|\"stagger\", got %q", prefix, st.Name, st.Duration)
			}
		case KindWOL:
			if _, err := net.ParseMAC(st.MAC); err != nil {
				return fmt.Errorf("%s (%q): wol step requires a valid mac: %v", prefix, st.Name, err)
			}
			if st.Broadcast != "" {
				if _, _, err := net.SplitHostPort(st.Broadcast); err != nil {
					return fmt.Errorf("%s (%q): wol broadcast must be host:port: %v", prefix, st.Name, err)
				}
			}
			if st.Poke != "" {
				if _, _, err := net.SplitHostPort(st.Poke); err != nil {
					return fmt.Errorf("%s (%q): wol poke must be host:port: %v", prefix, st.Name, err)
				}
			}
		default:
			return fmt.Errorf("%s (%q): unknown step kind %q (want cmd|wait_status|wait_state|delay|wol)", prefix, st.Name, st.Kind)
		}
	}
	return nil
}

// applyEnv overlays POWERSEQ_MQTT_* env vars on top of cfg, used for the systemd
// EnvironmentFile workflow where the secret isn't in the TOML.
func applyEnv(cfg *Config) {
	if v := os.Getenv("POWERSEQ_MQTT_BROKER"); v != "" {
		cfg.MQTT.Broker = v
	}
	if v := os.Getenv("POWERSEQ_MQTT_CLIENT_ID"); v != "" {
		cfg.MQTT.ClientID = v
	}
	if v := os.Getenv("POWERSEQ_MQTT_USER"); v != "" {
		cfg.MQTT.User = v
	}
	if v := os.Getenv("POWERSEQ_MQTT_PASSWORD"); v != "" {
		cfg.MQTT.Password = v
	}
	if v := os.Getenv("POWERSEQ_MQTT_SITE"); v != "" {
		cfg.MQTT.Site = v
	}
}
