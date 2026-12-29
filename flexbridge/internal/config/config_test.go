package config

import (
	"os"
	"path/filepath"
	"testing"
)

func load(t *testing.T, body string) (Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(&Flags{ConfigPath: p})
}

func TestLoad_PAOperateW(t *testing.T) {
	cfg, err := load(t, "[power_limit]\nmechanism = \"native\"\npa_operate_w = 60\n")
	if err != nil || cfg.PowerLimit.PAOperateW != 60 || cfg.PowerLimit.Mechanism != "native" {
		t.Errorf("got %+v, err %v", cfg.PowerLimit, err)
	}
	if cfg, err := load(t, ""); err != nil || cfg.PowerLimit.PAOperateW != 0 {
		t.Errorf("default: got %+v, err %v", cfg.PowerLimit, err)
	}
	for _, v := range []string{"-1", "101"} {
		if _, err := load(t, "[power_limit]\npa_operate_w = "+v+"\n"); err == nil {
			t.Errorf("pa_operate_w = %s accepted", v)
		}
	}
}
