// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config loads the autopush configuration.
//
// Precedence (highest wins): explicit CLI flag > config-file value > built-in
// default. The file carries the MQTT password, so on the target it must be
// 0600. The APNs key is a separate file named by apns.key_file; it is never
// in the config file and never in the repository. See
// docs/conventions/config-and-secrets.md.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// MQTT holds the broker settings and this slot's own address.
type MQTT struct {
	Broker   string `toml:"broker"`
	ClientID string `toml:"client_id"`
	Site     string `toml:"site"`
	Station  string `toml:"station"`
	Slot     string `toml:"slot"`
	User     string `toml:"user"`
	Password string `toml:"password"`
}

// Source names the 75auto slot the relay reads, site-relative
// "<station>/<slot>".
type Source struct {
	AutoOp string `toml:"auto_op"`
}

// APNs is the push provider setup. An empty KeyFile runs the relay without
// pushes (it still keeps tokens and the card state).
type APNs struct {
	KeyFile string `toml:"key_file"`
	KeyID   string `toml:"key_id"`
	TeamID  string `toml:"team_id"`
	// Topic is the bundle id with the Live Activity suffix.
	Topic string `toml:"topic"`
	// Environment is "sandbox" for development builds (Xcode, development
	// export) and "production" for TestFlight and App Store builds.
	Environment string `toml:"environment"`
}

// HTTP is the token endpoint for the phone.
type HTTP struct {
	Listen string `toml:"listen"`
	// AllowedSources are the CIDRs the endpoint answers. A request from any
	// other address gets 403 before its body is read.
	AllowedSources []string `toml:"allowed_sources"`
}

// State is the persistence location.
type State struct {
	Path string `toml:"path"`
}

// Config is the full runtime configuration.
type Config struct {
	Location string `toml:"location"`
	Host     string `toml:"host"`

	MQTT   MQTT   `toml:"mqtt"`
	Source Source `toml:"source"`
	APNs   APNs   `toml:"apns"`
	HTTP   HTTP   `toml:"http"`
	State  State  `toml:"state"`
}

// DefaultAllowedSources are the home LAN, the tailnet (IPv4 and IPv6) and
// loopback.
var DefaultAllowedSources = []string{
	"192.168.1.0/24",
	"100.64.0.0/10",
	"fd7a:115c:a1e0::/48",
	"127.0.0.0/8",
	"::1/128",
}

// Default returns the built-in defaults.
func Default() Config {
	return Config{
		MQTT:   MQTT{Slot: "autopush"},
		Source: Source{AutoOp: "hf/auto-op"},
		APNs: APNs{
			Topic:       "codeberg.kgbvax.hfConsole.push-type.liveactivity",
			Environment: "sandbox",
		},
		HTTP: HTTP{
			Listen:         ":8097",
			AllowedSources: append([]string(nil), DefaultAllowedSources...),
		},
		State: State{Path: "/var/lib/autopush/state.json"},
	}
}

// Load reads the TOML file at path over the defaults. A missing file is
// returned as an error wrapping fs.ErrNotExist. Unknown keys are an error: a
// misspelt key must not silently fall back to its default.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	dec := toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		var sme *toml.StrictMissingError
		if errors.As(err, &sme) {
			return Default(), fmt.Errorf("parse config %s: unknown key(s):\n%s", path, sme.String())
		}
		return Default(), fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, nil
}

var (
	slotRE  = regexp.MustCompile(`^[a-z0-9_-]+/[a-z0-9_-]+$`)
	keyIDRE = regexp.MustCompile(`^[A-Z0-9]{10}$`)
)

// Validate returns all problems joined.
func (c Config) Validate() error {
	var p []string
	if c.MQTT.Site == "" || c.MQTT.Station == "" || c.MQTT.Slot == "" {
		p = append(p, "mqtt.site, mqtt.station and mqtt.slot are required")
	}
	if c.Location == "" || c.Host == "" {
		p = append(p, "location and host are required (published in /meta)")
	}
	if !slotRE.MatchString(c.Source.AutoOp) {
		p = append(p, fmt.Sprintf("source.auto_op must be site-relative \"<station>/<slot>\" (got %q)", c.Source.AutoOp))
	}
	if c.APNs.Environment != "sandbox" && c.APNs.Environment != "production" {
		p = append(p, fmt.Sprintf("apns.environment must be \"sandbox\" or \"production\" (got %q)", c.APNs.Environment))
	}
	if c.APNs.KeyFile != "" {
		if !keyIDRE.MatchString(c.APNs.KeyID) || !keyIDRE.MatchString(c.APNs.TeamID) {
			p = append(p, "apns.key_id and apns.team_id must be the 10-character Apple ids when apns.key_file is set")
		}
		if c.APNs.Topic == "" {
			p = append(p, "apns.topic is required when apns.key_file is set")
		}
	}
	if c.HTTP.Listen == "" {
		p = append(p, "http.listen is required")
	}
	if len(c.HTTP.AllowedSources) == 0 {
		p = append(p, "http.allowed_sources must not be empty")
	}
	for _, s := range c.HTTP.AllowedSources {
		if _, err := netip.ParsePrefix(s); err != nil {
			p = append(p, fmt.Sprintf("http.allowed_sources: %q is not a CIDR", s))
		}
	}
	if c.State.Path == "" {
		p = append(p, "state.path is required")
	}
	if len(p) > 0 {
		return fmt.Errorf("config: %s", strings.Join(p, "; "))
	}
	return nil
}

// Prefixes returns the parsed allowed sources. Call it on a validated config.
func (c Config) Prefixes() []netip.Prefix {
	out := make([]netip.Prefix, 0, len(c.HTTP.AllowedSources))
	for _, s := range c.HTTP.AllowedSources {
		if pf, err := netip.ParsePrefix(s); err == nil {
			out = append(out, pf.Masked())
		}
	}
	return out
}

// SplitSlot splits a validated site-relative "<station>/<slot>".
func SplitSlot(rel string) (station, slot string) {
	station, slot, _ = strings.Cut(rel, "/")
	return station, slot
}
