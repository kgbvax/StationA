package main

import (
	"syscall"
	"testing"
)

// TestShutdownSignalsIncludeSIGTERM: systemd stops and restarts the unit with
// SIGTERM. Without it in the set, Go's default action kills the process and
// the graceful path (HTTP drain, MQTT offline publish) never runs.
func TestShutdownSignalsIncludeSIGTERM(t *testing.T) {
	var term, intr bool
	for _, s := range shutdownSignals {
		switch s {
		case syscall.SIGTERM:
			term = true
		case syscall.SIGINT:
			intr = true
		}
	}
	if !term || !intr {
		t.Errorf("shutdownSignals = %v, want SIGINT and SIGTERM", shutdownSignals)
	}
}
