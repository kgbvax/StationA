package config

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

func load(t *testing.T, path string) Config {
	t.Helper()
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	f := RegisterFlags(fs)
	f.ConfigPath = path
	c, err := Load(f)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The example file shows the defaults, so the two must be the same.
func TestTheExampleIsTheDefaults(t *testing.T) {
	c := load(t, "../../config.example.toml")
	if c != Defaults() {
		t.Fatalf("example %+v\ndefaults %+v", c, Defaults())
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFileAndEnv(t *testing.T) {
	t.Setenv("AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD", "s3cret")
	t.Setenv("AZILOOP_RXLOOPCTRL_BRIDGE_AZILOOP_ADDRESS", "aziloop:9000")
	p := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(p, []byte("[aziloop]\naddress = \"x:1\"\nrx_input = \"ant2\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := load(t, p)
	if c.MQTT.Password != "s3cret" || c.AziLoop.Address != "aziloop:9000" || c.AziLoop.RxInput != "ant2" {
		t.Fatalf("%+v", c)
	}
}

func TestValidate(t *testing.T) {
	for name, f := range map[string]func(*Config){
		"site":    func(c *Config) { c.MQTT.Site = "" },
		"address": func(c *Config) { c.AziLoop.Address = "bwpc" },
		"poll":    func(c *Config) { c.AziLoop.PollInterval = "50ms" },
	} {
		c := Defaults()
		f(&c)
		if c.Validate() == nil {
			t.Errorf("a bad %s gave no error", name)
		}
	}
}
