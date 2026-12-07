package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

func TestLoadAndValidate(t *testing.T) {
	path := writeTemp(t, `
location = "bauwagen"
host     = "shari"

[mqtt]
broker  = "tcp://broker.local:1883"
site    = "muehle"
station = "hf"

[wiring_map]
port1 = "dummy-load"
port4 = "ultrabeam"
port6 = "fan-dipole"
off   = "grounded"

[band_policy]
fallback = "fan-dipole"

[band_policy.bands]
ultrabeam  = ["20m", "15m"]
fan-dipole = ["40m", "80m"]

[band_follow]
resource = "ultrabeam"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MQTT.Slot != "antenna-select" {
		t.Errorf("slot default lost: %q", cfg.MQTT.Slot)
	}
	if cfg.BandFollow.Slot != "ant-ctrl" {
		t.Errorf("band_follow.slot default lost: %q", cfg.BandFollow.Slot)
	}
	// A config seeded before the antenna-mode lock existed has no key: the
	// lock tier still reads the canonical ant-mode slot.
	if cfg.MQTT.AntModeSlot != "ant-mode" {
		t.Errorf("mqtt.ant_mode_slot default lost: %q", cfg.MQTT.AntModeSlot)
	}
	if cfg.BandFollow.Resource != "ultrabeam" {
		t.Errorf("band_follow.resource = %q, want ultrabeam", cfg.BandFollow.Resource)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("valid config rejected: %v", err)
	}
	if got := cfg.ResourceToPort()["ultrabeam"]; got != "port4" {
		t.Errorf("ResourceToPort[ultrabeam] = %q, want port4", got)
	}
	if _, ok := cfg.ResourceToPort()["grounded"]; ok {
		t.Error("off/grounded should be excluded from ResourceToPort")
	}
}

func TestIdleTimeout(t *testing.T) {
	// Default is 30 minutes.
	if got := Default().Idle.TimeoutMinutes; got != 30 {
		t.Errorf("default idle timeout = %d, want 30", got)
	}

	// A config file can override it (integer minutes, matching the codebase's
	// integer-in-TOML convention — not a duration string).
	path := writeTemp(t, `
location = "bauwagen"
host     = "shari"

[mqtt]
broker  = "tcp://broker.local:1883"
site    = "muehle"
station = "hf"

[wiring_map]
port1 = "dummy-load"
port4 = "ultrabeam"
port6 = "fan-dipole"
off   = "grounded"

[band_policy]
fallback = "fan-dipole"

[band_policy.bands]
ultrabeam  = ["20m"]
fan-dipole = ["40m"]

[idle]
timeout_minutes = 45
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Idle.TimeoutMinutes != 45 {
		t.Errorf("idle timeout = %d, want 45", cfg.Idle.TimeoutMinutes)
	}

	if len(cfg.Idle.HoldSlots) != 0 {
		t.Errorf("hold_slots = %v, want none by default", cfg.Idle.HoldSlots)
	}

	// Hold slots are sibling slot names, never a path, a wildcard or the
	// reconciler's own slot.
	cfg.Idle.HoldSlots = []string{"recorder"}
	if err := cfg.Validate(); err != nil {
		t.Errorf("hold_slots [recorder] rejected: %v", err)
	}
	for _, bad := range []string{"", "muehle/hf/recorder", "#", "antenna-select"} {
		cfg.Idle.HoldSlots = []string{bad}
		if err := cfg.Validate(); err == nil {
			t.Errorf("hold_slots [%q] accepted", bad)
		}
	}
	cfg.Idle.HoldSlots = nil

	// Non-positive timeout is rejected.
	cfg.Idle.TimeoutMinutes = 0
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for idle.timeout_minutes = 0")
	}
}

func TestValidateMissingFallback(t *testing.T) {
	cfg := Config{
		Location:  "bauwagen",
		Host:      "shari",
		MQTT:      MQTT{Site: "muehle", Station: "hf"},
		WiringMap: map[string]string{"port2": "fan-dipole"},
		BandPolicy: BandPolicy{
			Bands: map[string][]string{"fan-dipole": {"40m"}},
		},
	}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for missing fallback")
	}
}

func TestValidateUnwiredResource(t *testing.T) {
	cfg := Config{
		Location:  "bauwagen",
		Host:      "shari",
		MQTT:      MQTT{Site: "muehle", Station: "hf"},
		WiringMap: map[string]string{"port2": "fan-dipole"},
		BandPolicy: BandPolicy{
			Bands:    map[string][]string{"ultrabeam": {"20m"}}, // ultrabeam not wired
			Fallback: "fan-dipole",
		},
	}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for band_policy resource not in wiring_map")
	}
}

func TestValidateUnwiredFollowResource(t *testing.T) {
	cfg := Config{
		Location:  "bauwagen",
		Host:      "shari",
		MQTT:      MQTT{Site: "muehle", Station: "hf"},
		WiringMap: map[string]string{"port2": "fan-dipole"},
		BandPolicy: BandPolicy{
			Bands:    map[string][]string{"fan-dipole": {"40m"}},
			Fallback: "fan-dipole",
		},
		BandFollow: BandFollow{Resource: "ultrabeam", Slot: "ant-ctrl"}, // not wired
	}
	if err := cfg.Validate(); err == nil {
		t.Error("expected error for band_follow.resource not in wiring_map")
	}
}

func TestValidateRequiresSiteStation(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err == nil {
		t.Error("expected error when site/station unset")
	}
}

func TestValidateOverlappingBandsToDifferentPorts(t *testing.T) {
	cfg := Config{
		Location: "bauwagen",
		Host:     "shari",
		MQTT:     MQTT{Site: "muehle", Station: "hf"},
		WiringMap: map[string]string{
			"port1": "dummy-load",
			"port4": "ultrabeam",
			"port6": "fan-dipole",
			"off":   "grounded",
		},
		BandPolicy: BandPolicy{
			Bands: map[string][]string{
				"ultrabeam":  {"20m", "15m"},
				"fan-dipole": {"20m", "40m"}, // 20m overlaps with ultrabeam -> different port
			},
			Fallback: "fan-dipole",
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for overlapping bands mapping to different ports")
	}
	want := `band "20m" maps to multiple switch ports`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("expected error to contain %q, got %q", want, err.Error())
	}
}

func TestValidateAlternates(t *testing.T) {
	cfg := Config{
		Location: "bauwagen", Host: "scmino",
		MQTT:      MQTT{Site: "muehle", Station: "hf"},
		WiringMap: map[string]string{"port3": "vertical", "port6": "fan-dipole"},
		BandPolicy: BandPolicy{
			Bands:      map[string][]string{"vertical": {"40m"}, "fan-dipole": {"80m"}},
			Fallback:   "fan-dipole",
			Alternates: map[string][]string{"40m": {"fan-dipole"}},
		},
		Idle: Idle{TimeoutMinutes: 30},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid alternates rejected: %v", err)
	}
	cfg.BandPolicy.Alternates["40m"] = []string{"longwire"}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "longwire") {
		t.Errorf("unwired alternate: err = %v, want a longwire problem", err)
	}
}

// TestExampleConfigValid keeps config.example.toml loadable and valid, including the
// 40m alternates table (a bare key starting with a digit).
func TestExampleConfigValid(t *testing.T) {
	cfg, err := Load("../../config.example.toml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := cfg.BandPolicy.Alternates["40m"]; len(got) != 1 || got[0] != "fan-dipole" {
		t.Errorf("alternates[40m] = %v, want [fan-dipole]", got)
	}
	if got := cfg.BandPolicy.Alternates["30m"]; len(got) != 1 || got[0] != "fan-dipole" {
		t.Errorf("alternates[30m] = %v, want [fan-dipole]", got)
	}
	if got := cfg.TunerFollow.AllResources(); len(got) != 2 || got[0] != "fan-dipole" || got[1] != "vertical" {
		t.Errorf("tuner_follow resources = %v, want [fan-dipole vertical]", got)
	}
	if got := cfg.TunerFollow.BandsFor("fan-dipole"); !slices.Contains(got, "40m") {
		t.Errorf("tuner_follow bands for fan-dipole = %v, want 40m in it", got)
	}
	if got := cfg.TunerFollow.BandsFor("vertical"); slices.Contains(got, "40m") {
		t.Errorf("tuner_follow bands for vertical = %v, want no 40m", got)
	}
	if cfg.StateDir != "/var/lib/antenna-select" {
		t.Errorf("StateDir = %q", cfg.StateDir)
	}
}

func TestValidateTunerFollowResources(t *testing.T) {
	base := func() Config {
		return Config{
			Location:  "bauwagen",
			Host:      "scmino",
			MQTT:      MQTT{Site: "muehle", Station: "hf"},
			WiringMap: map[string]string{"port3": "vertical", "port6": "fan-dipole"},
			BandPolicy: BandPolicy{
				Bands:    map[string][]string{"vertical": {"30m", "40m"}},
				Fallback: "fan-dipole",
			},
			Idle: Idle{TimeoutMinutes: 30},
		}
	}
	ok := base()
	ok.TunerFollow = TunerFollow{Enabled: true, Slot: "tuner", Resource: "fan-dipole", Resources: []string{"vertical"}}
	if err := ok.Validate(); err != nil {
		t.Errorf("resource + resources: %v", err)
	}
	only := base()
	only.TunerFollow = TunerFollow{Enabled: true, Slot: "tuner", Resources: []string{"vertical"}}
	if err := only.Validate(); err != nil {
		t.Errorf("resources alone: %v", err)
	}
	none := base()
	none.TunerFollow = TunerFollow{Enabled: true, Slot: "tuner"}
	if err := none.Validate(); err == nil {
		t.Error("expected error with no tuner_follow resource")
	}
	unwired := base()
	unwired.TunerFollow = TunerFollow{Enabled: true, Slot: "tuner", Resource: "fan-dipole", Resources: []string{"ultrabeam"}}
	if err := unwired.Validate(); err == nil {
		t.Error("expected error for an unwired tuner_follow resource")
	}
	perRes := base()
	perRes.TunerFollow = TunerFollow{Enabled: true, Slot: "tuner", Resource: "fan-dipole", Resources: []string{"vertical"},
		ResourceBands: map[string][]string{"fan-dipole": {"40m"}}}
	if err := perRes.Validate(); err != nil {
		t.Errorf("resource_bands for a tuner resource: %v", err)
	}
	stray := base()
	stray.TunerFollow = TunerFollow{Enabled: true, Slot: "tuner", Resource: "fan-dipole",
		ResourceBands: map[string][]string{"vertical": {"40m"}}}
	if err := stray.Validate(); err == nil {
		t.Error("expected error for resource_bands on a resource the ATU does not serve")
	}
}

func TestTunerFollowBandsFor(t *testing.T) {
	tf := TunerFollow{ATUBands: []string{"30m"}, ResourceBands: map[string][]string{"fan-dipole": {"30m", "40m"}}}
	if got := tf.BandsFor("fan-dipole"); len(got) != 2 || got[1] != "40m" {
		t.Errorf("BandsFor(fan-dipole) = %v, want [30m 40m]", got)
	}
	if got := tf.BandsFor("vertical"); len(got) != 1 || got[0] != "30m" {
		t.Errorf("BandsFor(vertical) = %v, want atu_bands [30m]", got)
	}
}
