package config

import (
	"testing"

	"github.com/BurntSushi/toml"
)

// TestExampleConfig keeps config.example.toml in step with the loader: every
// key must decode, and the result must validate.
func TestExampleConfig(t *testing.T) {
	const path = "../../config.example.toml"
	var cfg Config
	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		t.Fatalf("unknown keys in example: %v", u)
	}
	got, err := Load(&Flags{ConfigPath: path})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if got.MQTT.Slot != "pa" || !got.Control.AllowMode || !got.Control.AllowPower || got.Amp.Port != 10001 {
		t.Fatalf("unexpected example values: slot=%q allow_mode=%v port=%d", got.MQTT.Slot, got.Control.AllowMode, got.Amp.Port)
	}
}
