// Package config loads the antenna-select reconciler's persistent configuration.
//
// Precedence (highest wins): explicit CLI flag > config-file value > built-in default.
// The config file is a single TOML document that also carries the MQTT password, so on
// the target machine it must be 0600. See docs/conventions/config-and-secrets.md.
package config

import (
	"fmt"
	"os"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// MQTT holds the broker settings. Password is a secret; the file that contains it must
// be 0600 on the target machine.
type MQTT struct {
	Broker   string `toml:"broker"`
	ClientID string `toml:"client_id"`
	Site     string `toml:"site"`
	Station  string `toml:"station"`
	Slot     string `toml:"slot"`
	User     string `toml:"user"`
	Password string `toml:"password"`

	// AntModeSlot is the antenna-mode logic slot (same site/station) whose
	// retained /state carries the storm/maintenance lock: the lock tier
	// grounds the antenna and stands the follow bindings down. Empty disables
	// the lock tier. With no retained ant-mode state the station is unlocked,
	// so the default is safe before antmode is deployed.
	AntModeSlot string `toml:"ant_mode_slot"`
}

// BandPolicy maps antenna resources to the band names they serve (auto tier). Bands is
// resource-name -> band-name list; Fallback is the resource used for any band not listed
// (including 160m). Resource names must appear as values in the wiring map.
//
// Alternates is band-name -> other resources the operator may choose for that band
// instead of its default resource (the one Bands or Fallback resolves). The auto tier
// uses the operator's choice for that band only; every other band is unaffected. At
// Mühle: 40m defaults to the vertical, the fan-dipole is the alternate.
type BandPolicy struct {
	Bands      map[string][]string `toml:"bands"`
	Fallback   string              `toml:"fallback"`
	Alternates map[string][]string `toml:"alternates"`
}

// BandFollow is the controller-map binding (integration model §4): it makes the antenna
// behind Resource track the radio frequency by emitting intents to the controller slot
// named by Slot. Resource must be a wiring-map resource name; Slot is a slot address
// segment (canonical role, e.g. "ant-ctrl"). An empty Resource disables band-follow.
// Which antenna follows the radio is site configuration, never code.
type BandFollow struct {
	Resource string `toml:"resource"`
	Slot     string `toml:"slot"`
}

// PAFollow is the PA band-follow binding (integration model §7.1 soft binding
// pa.set_band ← radio.band): it makes the reconciler push the radio's band to the PA
// slot's /cmd so the amp is pre-positioned before transmit (the ACOM auto-bands by
// sensing the RF drive, which trips the amp on the 1st TX on a new band). Unlike
// BandFollow, the PA is NOT a passive wiring-map resource — it is always in the RF path
// regardless of which antenna is selected — so this binding is NOT gated on a switch
// port / antenna selection. Enabled defaults false; the deploy seed turns it on. No TX
// guard: PA hot-switch protection is handled in hardware (model/ACOM design).
type PAFollow struct {
	Enabled bool   `toml:"enabled"`
	Slot    string `toml:"slot"` // target slot, default "pa" (canonical role)
}

// TunerFollow is the ATU in-line binding (integration model §7.1 soft binding
// tuner.set_inline ← band_policy, §10 residual): it makes the reconciler engage the
// ATU in-line when the selected antenna is one of its resources (Resource plus
// Resources) and the band is one of ATUBands, and bypass it otherwise. At Mühle the
// ATU serves the fan dipole and the vertical (both non-resonant on 30m). Like BandFollow, this IS gated on
// antenna selection — the ATU only matters when its resource is in circuit. Unlike
// PAFollow, the tuner /cmd is NOT retained (self-heal from the retained radio/state
// replay at reconnect). Enabled defaults false; the deploy seed turns it on.
//
// ResourceBands replaces ATUBands for one resource: an antenna listed there uses its own
// band list, the others use ATUBands. At Mühle the fan dipole needs the ATU on 40m and
// the vertical does not, so the fan dipole has its own list.
type TunerFollow struct {
	Enabled       bool                `toml:"enabled"`
	Slot          string              `toml:"slot"`           // target slot, default "tuner" (canonical role)
	Resource      string              `toml:"resource"`       // wiring-map resource the ATU serves (e.g. "fan-dipole")
	Resources     []string            `toml:"resources"`      // further resources the ATU serves (e.g. ["vertical"])
	ATUBands      []string            `toml:"atu_bands"`      // non-resonant bands needing the ATU in-line
	ResourceBands map[string][]string `toml:"resource_bands"` // per-resource replacement for atu_bands
}

// BandsFor returns the bands on which the ATU goes in line for resource: its
// ResourceBands entry when it has one, else ATUBands.
func (t TunerFollow) BandsFor(resource string) []string {
	if bands, ok := t.ResourceBands[resource]; ok {
		return bands
	}
	return t.ATUBands
}

// AllResources returns Resource and Resources, without empty names and duplicates.
func (t TunerFollow) AllResources() []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range append([]string{t.Resource}, t.Resources...) {
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

// Idle is the walk-away safety timeout (integration model §10): after this long with no
// radio activity (a VFO/frequency change or a transmit), the reconciler grounds the
// antenna (target = off) to protect against lightning. Activity is inferred from
// radio/state (freq_hz change or tx == "tx"), not operator-set. The timeout is expressed
// in whole minutes (matching the codebase's integer-in-TOML convention; the reconciler
// converts to time.Duration).
//
// HoldSlots are sibling slots (same site/station, e.g. "recorder" for bmrec's HF
// lab) whose /state can hold the station in use: a consumer that uses the radio
// without a VFO change or a transmit (a receive-only recorder) would otherwise be
// grounded after the timeout. A hold counts as activity only while it is live —
// slot /status online, /state station_hold=true and before its hold_until (the
// publisher refreshes it; capped at 10 min from receipt) — and the timeout runs
// from when it ends. It never outranks the antenna-mode lock (storm grounding).
// Empty = no hold slots (the default).
type Idle struct {
	TimeoutMinutes int      `toml:"timeout_minutes"`
	HoldSlots      []string `toml:"hold_slots"`
}

// Config is the full runtime configuration for the reconciler.
type Config struct {
	// Location and Host are deployment facts published in /meta (integration model §3).
	Location string `toml:"location"`
	Host     string `toml:"host"`

	MQTT MQTT `toml:"mqtt"`
	// WiringMap maps switch ports (the switch's own port names — at Mühle "port1",
	// "port3", "port6", plus "off") to named passive resources. It is the single
	// editable place the antenna arrangement lives (integration model §4).
	WiringMap   map[string]string `toml:"wiring_map"`
	BandPolicy  BandPolicy        `toml:"band_policy"`
	BandFollow  BandFollow        `toml:"band_follow"`
	PAFollow    PAFollow          `toml:"pa_follow"`
	TunerFollow TunerFollow       `toml:"tuner_follow"`
	Idle        Idle              `toml:"idle"`

	// StateDir holds the reconciler's own persistent state (the operator's per-band
	// antenna choices, band-choice.json). systemd creates it (StateDirectory=).
	StateDir string `toml:"state_dir"`
}

// Default returns the built-in defaults. Maps are left nil; a usable deployment must
// supply wiring_map and band_policy via the config file. Band-follow is disabled until
// the config names a resource; its slot defaults to the canonical ant-ctrl role. PA
// follow is disabled by default (opt-in); its slot defaults to the canonical pa role.
func Default() Config {
	return Config{
		MQTT: MQTT{
			Slot:        "antenna-select",
			AntModeSlot: "ant-mode",
		},
		BandFollow:  BandFollow{Slot: "ant-ctrl"},
		PAFollow:    PAFollow{Slot: "pa"},
		TunerFollow: TunerFollow{Slot: "tuner"},
		Idle:        Idle{TimeoutMinutes: 30},
		StateDir:    "/var/lib/antenna-select",
	}
}

// Load reads the TOML file at path and overlays its values onto the built-in defaults.
// A missing file is returned as an error wrapping fs.ErrNotExist so the caller can
// distinguish "no file" from a malformed file.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := toml.Unmarshal(b, &cfg); err != nil {
		return Default(), fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, nil
}

// ResourceToPort inverts the wiring map into resource-name -> port (e.g. "ultrabeam" ->
// "port3"). The "off" entry is excluded — it is a position, not a routable resource.
func (c Config) ResourceToPort() map[string]string {
	out := make(map[string]string, len(c.WiringMap))
	for port, resource := range c.WiringMap {
		if port == "off" {
			continue
		}
		out[resource] = port
	}
	return out
}

// Validate checks that the policy is internally consistent: every resource referenced by
// the band policy (and the fallback) is wired to a port, and no band maps to more than
// one switch port. Returns all problems joined.
func (c Config) Validate() error {
	if c.MQTT.Site == "" || c.MQTT.Station == "" {
		return fmt.Errorf("config: mqtt.site and mqtt.station are required")
	}
	if c.Location == "" || c.Host == "" {
		return fmt.Errorf("config: location and host are required (deployment facts published in /meta, model §3)")
	}
	r2p := c.ResourceToPort()
	var problems []string
	seen := map[string]bool{}
	for resource := range c.BandPolicy.Bands {
		if _, ok := r2p[resource]; !ok {
			seen[resource] = true
		}
	}
	if c.BandPolicy.Fallback != "" {
		if _, ok := r2p[c.BandPolicy.Fallback]; !ok {
			seen[c.BandPolicy.Fallback] = true
		}
	} else {
		problems = append(problems, "band_policy.fallback is required (unmatched bands would resolve to nothing)")
	}
	if len(seen) > 0 {
		missing := make([]string, 0, len(seen))
		for r := range seen {
			missing = append(missing, r)
		}
		sort.Strings(missing)
		problems = append(problems, fmt.Sprintf("band_policy references resources not in wiring_map: %s", strings.Join(missing, ", ")))
	}
	bands := make([]string, 0, len(c.BandPolicy.Alternates))
	for band := range c.BandPolicy.Alternates {
		bands = append(bands, band)
	}
	sort.Strings(bands)
	for _, band := range bands {
		if band == "" || band == "unknown" {
			problems = append(problems, fmt.Sprintf("band_policy.alternates: %q is not a band", band))
		}
		for _, resource := range c.BandPolicy.Alternates[band] {
			if _, ok := r2p[resource]; !ok {
				problems = append(problems, fmt.Sprintf("band_policy.alternates.%s: resource %q is not in wiring_map", band, resource))
			}
		}
	}
	if overlaps := c.bandOverlaps(r2p); len(overlaps) > 0 {
		problems = append(problems, overlaps...)
	}
	if c.BandFollow.Resource != "" {
		if _, ok := r2p[c.BandFollow.Resource]; !ok {
			problems = append(problems, fmt.Sprintf("band_follow.resource %q is not in wiring_map", c.BandFollow.Resource))
		}
		if c.BandFollow.Slot == "" {
			problems = append(problems, "band_follow.slot is required when band_follow.resource is set")
		}
	}
	// PA follow is NOT gated on the wiring map: the PA is always in the RF path, not a
	// passive antenna resource. Only require a slot when the binding is enabled.
	if c.PAFollow.Enabled && c.PAFollow.Slot == "" {
		problems = append(problems, "pa_follow.slot is required when pa_follow.enabled is true")
	}
	// Tuner follow IS gated on wiring-map resources (the antennas the ATU serves).
	if c.TunerFollow.Enabled {
		if c.TunerFollow.Slot == "" {
			problems = append(problems, "tuner_follow.slot is required when tuner_follow.enabled is true")
		}
		resources := c.TunerFollow.AllResources()
		if len(resources) == 0 {
			problems = append(problems, "tuner_follow.resource or tuner_follow.resources is required when tuner_follow.enabled is true")
		}
		for _, r := range resources {
			if _, ok := r2p[r]; !ok {
				problems = append(problems, fmt.Sprintf("tuner_follow resource %q is not in wiring_map", r))
			}
		}
		var keys []string
		for r := range c.TunerFollow.ResourceBands {
			keys = append(keys, r)
		}
		sort.Strings(keys)
		for _, r := range keys {
			found := false
			for _, x := range resources {
				found = found || x == r
			}
			if !found {
				problems = append(problems, fmt.Sprintf("tuner_follow.resource_bands: %q is not a tuner_follow resource", r))
			}
		}
	}
	if c.Idle.TimeoutMinutes <= 0 {
		problems = append(problems, "idle.timeout_minutes must be positive")
	}
	for _, slot := range c.Idle.HoldSlots {
		if slot == "" || strings.ContainsAny(slot, "/+# ") || slot == c.MQTT.Slot {
			problems = append(problems, fmt.Sprintf("idle.hold_slots: %q is not a sibling slot name", slot))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("config: %s", strings.Join(problems, "; "))
	}
	return nil
}

// bandOverlaps checks whether any band is assigned to two resources that map to
// different switch ports. A band may be listed under multiple resources only when
// they are wired to the same port (harmless alias); conflicting wiring is reported
// so the config is deterministic and the antenna switch does not chatter.
func (c Config) bandOverlaps(r2p map[string]string) []string {
	if len(c.BandPolicy.Bands) == 0 {
		return nil
	}
	// band -> first port seen, plus set of conflicting ports.
	type conflict struct {
		firstPort string
		ports     map[string]bool
	}
	byBand := make(map[string]*conflict)
	var bands []string
	for resource, bandList := range c.BandPolicy.Bands {
		port, wired := r2p[resource]
		if !wired {
			continue // already reported as missing resource
		}
		for _, band := range bandList {
			if band == "" {
				continue
			}
			cc, ok := byBand[band]
			if !ok {
				cc = &conflict{firstPort: port, ports: map[string]bool{port: true}}
				byBand[band] = cc
				bands = append(bands, band)
				continue
			}
			cc.ports[port] = true
		}
	}
	sort.Strings(bands)
	var problems []string
	for _, band := range bands {
		cc := byBand[band]
		if len(cc.ports) <= 1 {
			continue
		}
		portList := make([]string, 0, len(cc.ports))
		for p := range cc.ports {
			portList = append(portList, p)
		}
		sort.Strings(portList)
		problems = append(problems, fmt.Sprintf("band %q maps to multiple switch ports: %s", band, strings.Join(portList, ", ")))
	}
	return problems
}
