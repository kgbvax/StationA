package main

import (
	"testing"
	"time"
)

// Review 2026-12-21 #30: after a healthy run the backoff restarts at the
// initial value; a short run keeps the escalation.
func TestBackoffResetsAfterHealthyRun(t *testing.T) {
	const initial, max = 2 * time.Second, 60 * time.Second
	b := initial
	for i := 0; i < 12; i++ {
		b = scaleBackoff(backoffAfterRun(b, initial, time.Second), max)
	}
	if b != max {
		t.Fatalf("short runs: backoff %v, want %v", b, max)
	}
	if got := backoffAfterRun(b, initial, healthyRun); got != initial {
		t.Fatalf("after healthy run: %v, want %v", got, initial)
	}
	if got := backoffAfterRun(b, initial, healthyRun-time.Second); got != max {
		t.Fatalf("after short run: %v, want %v", got, max)
	}
}
