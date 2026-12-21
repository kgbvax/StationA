package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stripIdleShutdown removes the idle shutdown the way an operator disables
// it: the shutdown_minutes line and every [[idle_shutdown]] block.
func stripIdleShutdown(s string) string {
	var out []string
	inBlock := false
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			inBlock = strings.HasPrefix(t, "[[idle_shutdown]]")
		}
		if inBlock || strings.HasPrefix(t, "shutdown_minutes") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func runMigrate(t *testing.T, path string) string {
	t.Helper()
	cmd := exec.Command("bash", "../../migrate-config.sh", path)
	cmd.Env = append(os.Environ(), "SHUTDOWN_MINUTES=120")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("migrate-config.sh: %v\n%s", err, out)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Migration 1 builds [[idle_shutdown]] from the live [[shutdown]] without the
// shack PC teardown (the idle shutdown never shuts bwpc down or cuts its
// mains), and the migrations are sticky: once applied, a removed idle
// shutdown is not added back by the next deploy.
func TestMigrateIdleShutdownSkipsPCStepsAndIsSticky(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	example, err := os.ReadFile("../../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(stripIdleShutdown(string(example))), 0o600); err != nil {
		t.Fatal(err)
	}

	migrated := runMigrate(t, path)
	cfg, err := Load(&Flags{ConfigPath: path})
	if err != nil {
		t.Fatalf("Load migrated: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate migrated: %v", err)
	}
	if cfg.Idle.ShutdownMinutes != 120 || len(cfg.IdleShutdown) == 0 {
		t.Fatalf("idle shutdown not added: shutdown_minutes=%d, %d steps", cfg.Idle.ShutdownMinutes, len(cfg.IdleShutdown))
	}
	last := cfg.IdleShutdown[len(cfg.IdleShutdown)-1]
	if last.Slot != "power/shack-pc" || last.Action != "sleep" {
		t.Errorf("last idle_shutdown step = %+v, want the bwpc sleep", last)
	}
	for _, st := range cfg.IdleShutdown[:len(cfg.IdleShutdown)-1] {
		if st.Kind == "wol" || strings.HasPrefix(st.Slot, "power/shack-pc") || st.Action == "shutdown" {
			t.Errorf("idle_shutdown copied a PC teardown step: %+v", st)
		}
		for _, sl := range st.Slots {
			if strings.HasPrefix(sl, "power/shack-pc") {
				t.Errorf("idle_shutdown copied a PC wait step: %+v", st)
			}
		}
	}
	for _, n := range []string{"1", "2", "3", "4"} {
		if !strings.HasPrefix(migrated, "# migrated: ") || !strings.Contains(migrated, "# migrated: "+n+" ") {
			t.Errorf("marker for migration %s missing", n)
		}
	}

	// Idempotent: a second run leaves the file byte for byte.
	if again := runMigrate(t, path); again != migrated {
		t.Errorf("second run changed the file")
	}

	// The operator disables the idle shutdown; the next deploy keeps it off.
	disabled := stripIdleShutdown(migrated)
	if err := os.WriteFile(path, []byte(disabled), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runMigrate(t, path); got != disabled {
		t.Errorf("migration re-added the removed idle shutdown:\n%s", got[len(disabled)-min(len(disabled), 200):])
	}
}
