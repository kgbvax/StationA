// Package config holds runtime configuration for flexbridge.
//
// flexbridge observes a FlexRadio 6000-series radio over the network and
// mirrors its state to MQTT using the station integration model. This
// package defines the configuration shape, defaults and loading (TOML file
// + flags + env overrides for the [mqtt] section).
package config

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is the top-level configuration.
type Config struct {
	// RadioHost is the radio hostname/IP. Empty -> use UDP discovery.
	RadioHost string `toml:"radio_host"`
	// RadioSerial, when non-empty, selects a specific discovered radio by
	// serial number. Empty -> first discovered radio.
	RadioSerial string `toml:"radio_serial"`
	// BandTargetStation selects the SmartSDR GUI client whose panadapters
	// set_band may change. Matched case-insensitively against the client's
	// station= name, then against program=. Empty -> set_band acts only when
	// exactly one GUI client owns panadapters (ambiguous = logged no-op).
	BandTargetStation string `toml:"band_target_station"`

	MQTT       MQTTConfig       `toml:"mqtt"`
	Log        LogConfig        `toml:"log"`
	PowerLimit PowerLimitConfig `toml:"power_limit"`
	Split      SplitConfig      `toml:"split"`
	Rigctld    RigctldConfig    `toml:"rigctld"`
}

// RigctldConfig controls the Hamlib rigctld emulation (internal/rigctld).
type RigctldConfig struct {
	// Listen is the TCP address of the rigctld emulation, e.g. "0.0.0.0:4535".
	// Empty (default) disables it. Port 4532 (the hamlib default) is taken by
	// rigctld-ic9700 on scmino, so the station uses 4535.
	Listen string `toml:"listen"`
}

// SplitConfig controls what the bridge does when slice A changes band while
// the radio works split.
type SplitConfig struct {
	// AllowCrossBand keeps the split (RX on the new band, TX on the old one).
	// false (default): slice A takes TX and the split slice is removed.
	AllowCrossBand bool `toml:"allow_cross_band"`
}

// PowerLimitConfig selects how the set_rf_power_limit ceiling is enforced
// (see internal/bridge/powerlimit.go).
type PowerLimitConfig struct {
	// Mechanism is "clamp" (lower rfpower/tunepower above the ceiling; the
	// default), "native" (drive the radio's own max_power_level) or "both".
	Mechanism string `toml:"mechanism"`
	// PAOperateW, when > 0, ties the ceiling to the PA slot of the same
	// station (<site>/<station>/pa): this many watts while the PA is in
	// operate, no ceiling in standby. 0 (default) turns the rule off.
	PAOperateW int `toml:"pa_operate_w"`
}

// MQTTConfig holds broker connection settings and station-model addressing.
type MQTTConfig struct {
	Broker          string `toml:"broker"`
	ClientID        string `toml:"client_id"`
	User            string `toml:"user"`
	Password        string `toml:"password"`
	DiscoveryPrefix string `toml:"discovery_prefix"`
	// PublishHADiscovery gates the legacy embedded HA discovery. It defaults to
	// false now that a standalone consumer (hadiscovery) renders discovery from
	// this bridge's consumer-neutral `expose` block in /meta (integration model
	// §9). Set true only to fall back to the embedded discovery during migration.
	PublishHADiscovery bool `toml:"publish_ha_discovery"`

	// Station-model slot addressing: <site>/<station>/<slot>
	Site     string `toml:"site"`     // e.g. "muehle"
	Station  string `toml:"station"`  // e.g. "hf"
	Slot     string `toml:"slot"`     // e.g. "radio"
	Location string `toml:"location"` // physical location label, e.g. "bauwagen"
}

// LogConfig controls logging verbosity.
type LogConfig struct {
	Level string `toml:"level"`
}

// Defaults returns a Config with sensible default values.
func Defaults() Config {
	return Config{
		RadioHost:   "",
		RadioSerial: "",
		MQTT: MQTTConfig{
			Broker:          "tcp://127.0.0.1:1883",
			ClientID:        "flexbridge",
			DiscoveryPrefix: "homeassistant",
			Slot:            "radio",
		},
		Log:        LogConfig{Level: "info"},
		PowerLimit: PowerLimitConfig{Mechanism: "clamp"},
	}
}

// Flags describes the command-line flags flexbridge understands.
type Flags struct {
	ConfigPath string
	LogLevel   string
}

// RegisterFlags wires flexbridge's flags onto fs.
func RegisterFlags(fs *flag.FlagSet) *Flags {
	var f Flags
	fs.StringVar(&f.ConfigPath, "config", "/etc/flexbridge/config.toml", "path to config file")
	fs.StringVar(&f.LogLevel, "log.level", "", "log level (debug|info|warn|error); overrides config")
	return &f
}

// Load reads the TOML config file (if present), applies defaults and env
// overrides, and applies the flag overrides from f. An empty/missing
// config file is not an error: defaults are used.
func Load(f *Flags) (Config, error) {
	cfg := Defaults()

	if data, err := os.ReadFile(f.ConfigPath); err == nil {
		md, err := toml.Decode(string(data), &cfg)
		if err != nil {
			return Config{}, fmt.Errorf("decode %s: %w", f.ConfigPath, err)
		}
		if undecoded := md.Undecoded(); len(undecoded) > 0 {
			_ = undecoded // intentionally not fatal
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
	if cfg.MQTT.DiscoveryPrefix == "" {
		cfg.MQTT.DiscoveryPrefix = "homeassistant"
	}
	if cfg.MQTT.Slot == "" {
		cfg.MQTT.Slot = "radio"
	}
	cfg.PowerLimit.Mechanism = strings.ToLower(strings.TrimSpace(cfg.PowerLimit.Mechanism))
	switch cfg.PowerLimit.Mechanism {
	case "":
		cfg.PowerLimit.Mechanism = "clamp"
	case "clamp", "native", "both":
	default:
		return Config{}, fmt.Errorf("power_limit.mechanism %q: want clamp, native or both", cfg.PowerLimit.Mechanism)
	}
	if w := cfg.PowerLimit.PAOperateW; w < 0 || w > 100 {
		return Config{}, fmt.Errorf("power_limit.pa_operate_w %d: want 0..100 (0 = off)", w)
	}

	return cfg, nil
}

// applyEnv overlays FLEXBRIDGE_* env vars on top of cfg, used for the
// systemd EnvironmentFile workflow where secrets aren't in the TOML.
func applyEnv(cfg *Config) {
	if v := os.Getenv("FLEXBRIDGE_MQTT_BROKER"); v != "" {
		cfg.MQTT.Broker = v
	}
	if v := os.Getenv("FLEXBRIDGE_MQTT_CLIENT_ID"); v != "" {
		cfg.MQTT.ClientID = v
	}
	if v := os.Getenv("FLEXBRIDGE_MQTT_USER"); v != "" {
		cfg.MQTT.User = v
	}
	if v := os.Getenv("FLEXBRIDGE_MQTT_PASSWORD"); v != "" {
		cfg.MQTT.Password = v
	}
	if v := os.Getenv("FLEXBRIDGE_RADIO_HOST"); v != "" {
		cfg.RadioHost = v
	}
	if v := os.Getenv("FLEXBRIDGE_RADIO_SERIAL"); v != "" {
		cfg.RadioSerial = v
	}
	if v := os.Getenv("FLEXBRIDGE_BAND_TARGET_STATION"); v != "" {
		cfg.BandTargetStation = v
	}
	if v := os.Getenv("FLEXBRIDGE_SITE"); v != "" {
		cfg.MQTT.Site = v
	}
	if v := os.Getenv("FLEXBRIDGE_STATION"); v != "" {
		cfg.MQTT.Station = v
	}
	if v := os.Getenv("FLEXBRIDGE_SLOT"); v != "" {
		cfg.MQTT.Slot = v
	}
}
