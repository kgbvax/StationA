package main

import (
	"testing"
	"time"
)

// After a healthy run (>= 1 min) the reconnect backoff starts over; after a
// short run it keeps escalating, so a link that keeps failing fast still
// reaches maxBackoff.
func TestBackoffResetsAfterHealthyRun(t *testing.T) {
	b := initialBackoff
	for i := 0; i < 20; i++ { // many short drops pin it at the maximum
		b = scaleBackoff(resetBackoffAfterHealthyRun(b, time.Second), maxBackoff)
	}
	if b != maxBackoff {
		t.Fatalf("after repeated short runs backoff = %v, want %v", b, maxBackoff)
	}
	if got := resetBackoffAfterHealthyRun(b, 59*time.Second); got != maxBackoff {
		t.Errorf("short run: backoff = %v, want %v kept", got, maxBackoff)
	}
	if got := resetBackoffAfterHealthyRun(b, healthyRunForReset); got != initialBackoff {
		t.Errorf("healthy run: backoff = %v, want %v", got, initialBackoff)
	}
}
