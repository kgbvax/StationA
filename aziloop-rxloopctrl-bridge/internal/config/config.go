// Package config holds runtime configuration for aziloop-rxloopctrl-bridge.
//
// aziloop-rxloopctrl-bridge bridges the QuietRadio AziLoop DF-72 to MQTT using
// the station integration model (slot muehle/hf/rx-loop-ctrl). It polls the
// AziLoop API over UDP and publishes the state of the loop. This package defines the configuration shape, defaults and loading
// (TOML file + flags + env overrides for the [mqtt] and [aziloop] sections).
package config

import (
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the top-level configuration.
type Config struct {
	AziLoop AziLoopConfig `toml:"aziloop"`
	MQTT    MQTTConfig    `toml:"mqtt"`
	Log     LogConfig     `toml:"log"`
	Device  DeviceConfig  `toml:"device"`
	// Host is the compute node the adapter runs on (model §3, §8.1 item 5),
	// published in /meta. Defaults to "scmino".
	Host string `toml:"host"`
}

// AziLoopConfig holds the endpoint of the AziLoop API and the radio inputs.
type AziLoopConfig struct {
	// Address is host:port of the API: the PC with the AziLoop app, later the
	// control box (CIU) itself. Use a host name, because IP addresses change.
	Address string `toml:"address"`
	// PollInterval is how often the status is read (Go duration, for example "2s").
	PollInterval string `toml:"poll_interval"`
	// RxInput is the radio input with the loop, as select_rx of hf/radio
	// names it. RxInputMain is the input with the transmit antenna. The
	// bridge only publishes them, for consumers that switch the radio.
	RxInput     string `toml:"rx_input"`
	RxInputMain string `toml:"rx_input_main"`
}

// MQTTConfig holds broker connection settings and station-model addressing.
type MQTTConfig struct {
	Broker   string `toml:"broker"`
	ClientID string `toml:"client_id"`
	User     string `toml:"user"`
	Password string `toml:"password"`

	// Station-model slot addressing: <site>/<station>/<slot>
	Site     string `toml:"site"`     // e.g. "muehle"
	Station  string `toml:"station"`  // e.g. "hf"
	Slot     string `toml:"slot"`     // e.g. "rx-loop-ctrl"
	Location string `toml:"location"` // physical location label, e.g. "bauwagen"
}

// LogConfig controls logging verbosity.
type LogConfig struct {
	Level string `toml:"level"`
}

// DeviceConfig describes the fronted loop controller for /meta.
type DeviceConfig struct {
	Model string `toml:"model"` // e.g. "AziLoop DF-72"
	Link  string `toml:"link"`  // transport to the API, e.g. "ethernet"
}

// Defaults returns a Config with sensible default values.
func Defaults() Config {
	return Config{
		Host: "scmino",
		AziLoop: AziLoopConfig{
			Address:      "bwpc:8022",
			PollInterval: "2s",
			RxInput:      "rx_a",
			RxInputMain:  "ant1",
		},
		MQTT: MQTTConfig{
			Broker:   "tcp://127.0.0.1:1883",
			ClientID: "",
			User:     "hf",
			Site:     "muehle",
			Station:  "hf",
			Slot:     "rx-loop-ctrl",
			Location: "bauwagen",
		},
		Log:    LogConfig{Level: "info"},
		Device: DeviceConfig{Model: "AziLoop DF-72", Link: "ethernet"},
	}
}

// Flags describes the command-line flags aziloop-rxloopctrl-bridge understands.
type Flags struct {
	ConfigPath string
	LogLevel   string
	Debug      bool
}

// RegisterFlags wires aziloop-rxloopctrl-bridge's flags onto fs.
func RegisterFlags(fs *flag.FlagSet) *Flags {
	var f Flags
	fs.StringVar(&f.ConfigPath, "config", "/etc/aziloop-rxloopctrl-bridge/config.toml", "path to config file")
	fs.StringVar(&f.LogLevel, "log.level", "", "log level (debug|info|warn|error); overrides config")
	fs.BoolVar(&f.Debug, "debug", false, "log the frames of the AziLoop API")
	return &f
}

// Load reads the TOML config file (if present), applies defaults and env
// overrides, and applies the flag overrides from f. An empty/missing config
// file is not an error: defaults are used.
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
	if cfg.MQTT.Slot == "" {
		cfg.MQTT.Slot = "rx-loop-ctrl"
	}
	if cfg.Device.Model == "" {
		cfg.Device.Model = "AziLoop DF-72"
	}
	if cfg.Device.Link == "" {
		cfg.Device.Link = "ethernet"
	}
	if cfg.Host == "" {
		cfg.Host = "scmino"
	}

	return cfg, nil
}

// Validate checks that the config is usable. Station-model addressing is
// mandatory (model §2/§8.1): without site and station the slot topics would be
// malformed.
func (c Config) Validate() error {
	if c.MQTT.Site == "" || c.MQTT.Station == "" {
		return fmt.Errorf("mqtt site and station must be configured for station-model addressing")
	}
	if _, _, err := net.SplitHostPort(c.AziLoop.Address); err != nil {
		return fmt.Errorf("aziloop.address: %w", err)
	}
	if _, err := c.PollDuration(); err != nil {
		return err
	}
	return nil
}

// applyEnv overlays AZILOOP_RXLOOPCTRL_BRIDGE_* env vars on top of cfg, used for the
// systemd EnvironmentFile workflow where the secret isn't in the TOML. The
// prefix is the dir name uppercased with hyphens → underscores (see
// docs/conventions/naming.md).
func applyEnv(cfg *Config) {
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_BROKER"); v != "" {
		cfg.MQTT.Broker = v
	}
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_CLIENT_ID"); v != "" {
		cfg.MQTT.ClientID = v
	}
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_USER"); v != "" {
		cfg.MQTT.User = v
	}
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD"); v != "" {
		cfg.MQTT.Password = v
	}
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_SITE"); v != "" {
		cfg.MQTT.Site = v
	}
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_STATION"); v != "" {
		cfg.MQTT.Station = v
	}
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_SLOT"); v != "" {
		cfg.MQTT.Slot = v
	}
	if v := os.Getenv("AZILOOP_RXLOOPCTRL_BRIDGE_AZILOOP_ADDRESS"); v != "" {
		cfg.AziLoop.Address = v
	}
}

// PollDuration parses aziloop.poll_interval (minimum 200ms).
func (c Config) PollDuration() (time.Duration, error) {
	d, err := time.ParseDuration(c.AziLoop.PollInterval)
	if err != nil || d < 200*time.Millisecond {
		return 0, fmt.Errorf("aziloop.poll_interval %q must be a duration >= 200ms", c.AziLoop.PollInterval)
	}
	return d, nil
}
