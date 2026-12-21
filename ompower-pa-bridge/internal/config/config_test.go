package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsWithoutFile(t *testing.T) {
	cfg, err := Load(&Flags{ConfigPath: filepath.Join(t.TempDir(), "missing.toml")})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Amp.Port != 10001 || cfg.MQTT.Slot != "pa" || cfg.Control.AllowMode || cfg.Device.Link != "lan" {
		t.Fatalf("defaults = %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFileEnvAndFlags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(p, []byte(`
[amp]
address = "om2000"
[control]
allow_mode = true
[mqtt]
slot = "pa-om"
`), 0o600)
	t.Setenv("OMPOWER_PA_BRIDGE_MQTT_PASSWORD", "secret")
	t.Setenv("OMPOWER_PA_BRIDGE_AMP_PORT", "10002")
	cfg, err := Load(&Flags{ConfigPath: p, LogLevel: "DEBUG"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Amp.Address != "om2000" || cfg.Amp.Port != 10002 || !cfg.Control.AllowMode ||
		cfg.MQTT.Slot != "pa-om" || cfg.MQTT.Password != "secret" || cfg.Log.Level != "debug" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestValidateRejectsConfigPort(t *testing.T) {
	cfg := Defaults()
	cfg.Amp.Port = 9999
	if err := cfg.Validate(); err == nil {
		t.Fatal("port 9999 accepted")
	}
	cfg = Defaults()
	cfg.MQTT.Site = ""
	if err := cfg.Validate(); err == nil {
		t.Fatal("empty site accepted")
	}
}

func TestBadTOML(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(p, []byte("[amp\n"), 0o600)
	if _, err := Load(&Flags{ConfigPath: p}); err == nil {
		t.Fatal("bad TOML accepted")
	}
}
