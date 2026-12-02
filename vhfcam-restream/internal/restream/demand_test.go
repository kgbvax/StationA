// SPDX-License-Identifier: AGPL-3.0-or-later

package restream

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDemandTTLAndHolders(t *testing.T) {
	now := time.Unix(1000, 0)
	ttl := 60 * time.Second
	d := NewDemand(func() time.Duration { return ttl })
	d.now = func() time.Time { return now }

	if d.Active() {
		t.Fatal("fresh demand must be idle")
	}
	d.Touch()
	select {
	case <-d.Wake():
	default:
		t.Fatal("Touch from idle must signal wake")
	}
	now = now.Add(59 * time.Second)
	if !d.Active() {
		t.Fatal("must stay active inside the ttl")
	}
	now = now.Add(2 * time.Second)
	if d.Active() {
		t.Fatal("must go idle after the ttl")
	}
	d.Hold("recording", true)
	now = now.Add(time.Hour)
	if !d.Active() {
		t.Fatal("a holder keeps the demand on")
	}
	d.Hold("recording", false)
	if !d.Active() {
		t.Fatal("releasing a holder starts the idle timer, not an instant stop")
	}
	now = now.Add(61 * time.Second)
	if d.Active() {
		t.Fatal("idle after the holder released and the ttl passed")
	}
	ttl = 0
	if !d.Active() {
		t.Fatal("ttl 0 means always on")
	}
}

func TestRunDemandDriven(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	bin := fakeFFmpeg(t, `echo x >> `+marker+`; exec sleep 60`)
	s := testSupervisor(t, bin, 60)
	d := NewDemand(func() time.Duration { return 2 * time.Second })
	idled := make(chan struct{}, 1)
	s.WithDemand(d, func() { idled <- struct{}{} })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("ffmpeg started without demand")
	}
	d.Touch()
	waitFor(t, 3*time.Second, "ffmpeg start on demand", func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	select {
	case <-idled:
	case <-time.After(8 * time.Second):
		t.Fatal("ffmpeg was not stopped after the demand lapsed")
	}
	// A second touch starts it again.
	d.Touch()
	waitFor(t, 3*time.Second, "second start", func() bool {
		b, _ := os.ReadFile(marker)
		return strings.Count(string(b), "x") == 2
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
