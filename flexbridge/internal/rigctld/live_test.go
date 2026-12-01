// SPDX-License-Identifier: AGPL-3.0-or-later

package rigctld

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestServeForRigctl serves a fake rig on RIGCTL_LIVE_ADDR (for example
// 127.0.0.1:14598) for 40 seconds, so the real Hamlib client can be pointed at
// it: rigctl -m 2 -r 127.0.0.1:14598 f. RIGCTL_LIVE_SECONDS sets the run time
// (default 40). Set commands are logged to stderr and the last values are
// printed at the end. Skipped unless the address variable is set.
func TestServeForRigctl(t *testing.T) {
	addr := os.Getenv("RIGCTL_LIVE_ADDR")
	if addr == "" {
		t.Skip("set RIGCTL_LIVE_ADDR to serve a fake rig for the real rigctl client")
	}
	secs := 40
	if v, err := strconv.Atoi(os.Getenv("RIGCTL_LIVE_SECONDS")); err == nil && v > 0 {
		secs = v
	}
	s, r := newTest()
	s.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()
	_ = s.ListenAndServe(ctx, addr)
	t.Logf("fake rig after the run: freq set=%d mode set=%q", r.freq, r.mode)
}
