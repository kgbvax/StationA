// Package config holds runtime configuration for ompower-pa-bridge.
//
// ompower-pa-bridge bridges an OM Power amplifier (OM2000A+) to MQTT using the
// station integration model (slot muehle/hf/pa). It speaks the amplifier's
// LAN protocol (Lantronix XPort tunnel, TCP 10001). This package defines the
// configuration shape, defaults and loading (TOML file + flags + env
// overrides).
package config

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is the top-level configuration.
type Config struct {
	Amp     AmpConfig     `toml:"amp"`
	Control ControlConfig `toml:"control"`
	MQTT    MQTTConfig    `toml:"mqtt"`
	Log     LogConfig     `toml:"log"`
	Device  DeviceConfig  `toml:"device"`
	// Host is the compute node the bridge runs on, published in /meta.
	Host string `toml:"host"`
}

// AmpConfig addresses the amplifier's XPort data tunnel.
type AmpConfig struct {
	Address string `toml:"address"` // host or IP of the amplifier
	Port    int    `toml:"port"`    // XPort tunnel port, 10001
}

// ControlConfig gates the commands that change the amplifier's state.
type ControlConfig struct {
	// AllowMode enables /cmd set_mode. The protocol's operate command ("O")
	// is a toggle inferred from the vendor program and not yet confirmed on
	// the wire, so it is off until a packet capture confirms it.
	AllowMode bool `toml:"allow_mode"`
}

// MQTTConfig holds broker connection settings and station-model addressing.
type MQTTConfig struct {
	Broker   string `toml:"broker"`
	ClientID string `toml:"client_id"`
	User     string `toml:"user"`
	Password string `toml:"password"`
	Site     string `toml:"site"`
	Station  string `toml:"station"`
	Slot     string `toml:"slot"`
	Location string `toml:"location"`
}

// LogConfig controls logging verbosity.
type LogConfig struct {
	Level string `toml:"level"`
}

// DeviceConfig describes the amplifier for /meta. Model and serial are
// replaced by the amplifier's own INFO reply once it arrives.
type DeviceConfig struct {
	Model     string   `toml:"model"`
	Serial    string   `toml:"serial"`
	Link      string   `toml:"link"`
	MaxPowerW int      `toml:"max_power_w"`
	Bands     []string `toml:"bands"`
}

// Defaults returns a Config with the built-in default values.
func Defaults() Config {
	return Config{
		Host: "scmino",
		Amp:  AmpConfig{Address: "192.168.1.211", Port: 10001},
		MQTT: MQTTConfig{
			Broker:   "tcp://127.0.0.1:1883",
			User:     "hf",
			Site:     "muehle",
			Station:  "hf",
			Slot:     "pa",
			Location: "bauwagen",
		},
		Log: LogConfig{Level: "info"},
		Device: DeviceConfig{
			Model:     "OM2000A+",
			Link:      "lan",
			MaxPowerW: 1500,
			Bands:     []string{"160m", "80m", "40m", "30m", "20m", "17m", "15m", "12m", "10m"},
		},
	}
}

// Flags describes the command-line flags.
type Flags struct {
	ConfigPath string
	LogLevel   string
	Debug      bool
}

// RegisterFlags wires the flags onto fs.
func RegisterFlags(fs *flag.FlagSet) *Flags {
	var f Flags
	fs.StringVar(&f.ConfigPath, "config", "/etc/ompower-pa-bridge/config.toml", "path to config file")
	fs.StringVar(&f.LogLevel, "log.level", "", "log level (debug|info|warn|error); overrides config")
	fs.BoolVar(&f.Debug, "debug", false, "log all amplifier I/O")
	return &f
}

// Load reads the TOML config file (a missing file means defaults), applies
// env overrides and the flag overrides.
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
	def := Defaults()
	if cfg.Log.Level == "" {
		cfg.Log.Level = def.Log.Level
	}
	if cfg.MQTT.Slot == "" {
		cfg.MQTT.Slot = def.MQTT.Slot
	}
	if cfg.Amp.Port == 0 {
		cfg.Amp.Port = def.Amp.Port
	}
	if cfg.Device.Model == "" {
		cfg.Device.Model = def.Device.Model
	}
	if cfg.Device.Link == "" {
		cfg.Device.Link = def.Device.Link
	}
	if cfg.Device.MaxPowerW == 0 {
		cfg.Device.MaxPowerW = def.Device.MaxPowerW
	}
	if len(cfg.Device.Bands) == 0 {
		cfg.Device.Bands = def.Device.Bands
	}
	if cfg.Host == "" {
		cfg.Host = def.Host
	}
	return cfg, nil
}

// Validate checks that the config is usable.
func (c Config) Validate() error {
	if c.MQTT.Site == "" || c.MQTT.Station == "" {
		return fmt.Errorf("mqtt site and station must be configured for station-model addressing")
	}
	if c.Amp.Address == "" {
		return fmt.Errorf("amp address must be configured")
	}
	if c.Amp.Port <= 0 || c.Amp.Port > 65535 {
		return fmt.Errorf("amp port %d out of range", c.Amp.Port)
	}
	if c.Amp.Port == 9999 {
		return fmt.Errorf("amp port 9999 is the XPort configuration port; use the data tunnel port (10001)")
	}
	return nil
}

// applyEnv overlays OMPOWER_PA_BRIDGE_* env vars (systemd EnvironmentFile).
func applyEnv(cfg *Config) {
	str := map[string]*string{
		"OMPOWER_PA_BRIDGE_MQTT_BROKER":    &cfg.MQTT.Broker,
		"OMPOWER_PA_BRIDGE_MQTT_CLIENT_ID": &cfg.MQTT.ClientID,
		"OMPOWER_PA_BRIDGE_MQTT_USER":      &cfg.MQTT.User,
		"OMPOWER_PA_BRIDGE_MQTT_PASSWORD":  &cfg.MQTT.Password,
		"OMPOWER_PA_BRIDGE_MQTT_SITE":      &cfg.MQTT.Site,
		"OMPOWER_PA_BRIDGE_MQTT_STATION":   &cfg.MQTT.Station,
		"OMPOWER_PA_BRIDGE_MQTT_SLOT":      &cfg.MQTT.Slot,
		"OMPOWER_PA_BRIDGE_AMP_ADDRESS":    &cfg.Amp.Address,
	}
	for k, p := range str {
		if v := os.Getenv(k); v != "" {
			*p = v
		}
	}
	if v := os.Getenv("OMPOWER_PA_BRIDGE_AMP_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Amp.Port = n
		}
	}
}
