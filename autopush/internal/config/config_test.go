// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func valid() Config {
	c := Default()
	c.Location, c.Host = "bauwagen", "scmino"
	c.MQTT.Site, c.MQTT.Station = "muehle", "hf"
	return c
}

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultsAreValid(t *testing.T) {
	c := valid()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.MQTT.Slot != "autopush" || c.Source.AutoOp != "hf/auto-op" || c.APNs.Environment != "sandbox" ||
		c.HTTP.Listen != ":8097" || c.State.Path != "/var/lib/autopush/state.json" ||
		c.APNs.Topic != "codeberg.kgbvax.hfConsole.push-type.liveactivity" {
		t.Fatalf("defaults = %+v", c)
	}
	if len(c.Prefixes()) != len(DefaultAllowedSources) {
		t.Fatalf("prefixes = %v", c.Prefixes())
	}
}

func TestUnknownKeyNamesTheKey(t *testing.T) {
	_, err := Load(write(t, "[apns]\nkey_fil = \"/x\"\n"))
	if err == nil || !strings.Contains(err.Error(), "key_fil") {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingFileWrapsNotExist(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "none.toml"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoKeyFileIsValid(t *testing.T) {
	c := valid()
	c.APNs.KeyFile, c.APNs.KeyID, c.APNs.TeamID = "", "", ""
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadOverDefaults(t *testing.T) {
	c, err := Load(write(t, `location = "bauwagen"
host = "scmino"
[mqtt]
site = "muehle"
station = "hf"
[apns]
key_file = "/etc/autopush/apns.p8"
key_id = "ABC123DEFG"
team_id = "8SXNY6X74V"
environment = "production"
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.APNs.Environment != "production" || c.HTTP.Listen != ":8097" {
		t.Fatalf("cfg = %+v", c)
	}
}

func TestValidateRefuses(t *testing.T) {
	cases := map[string]func(*Config){
		"environment":     func(c *Config) { c.APNs.Environment = "prod" },
		"key ids":         func(c *Config) { c.APNs.KeyFile, c.APNs.KeyID = "/k.p8", "short" },
		"source slot":     func(c *Config) { c.Source.AutoOp = "auto-op" },
		"allowed sources": func(c *Config) { c.HTTP.AllowedSources = []string{"192.168.1.0/33"} },
		"no sources":      func(c *Config) { c.HTTP.AllowedSources = nil },
		"site":            func(c *Config) { c.MQTT.Site = "" },
		"listen":          func(c *Config) { c.HTTP.Listen = "" },
		"state":           func(c *Config) { c.State.Path = "" },
	}
	for name, mut := range cases {
		c := valid()
		mut(&c)
		if c.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
