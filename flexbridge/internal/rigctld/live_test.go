// SPDX-License-Identifier: AGPL-3.0-or-later

package rigctld

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestServeForRigctl serves a fake rig on RIGCTL_LIVE_ADDR (for example
// 127.0.0.1:14598) for 40 seconds, so the real Hamlib client can be pointed at
// it: rigctl -m 2 -r 127.0.0.1:14598 f. Skipped unless the variable is set.
func TestServeForRigctl(t *testing.T) {
	addr := os.Getenv("RIGCTL_LIVE_ADDR")
	if addr == "" {
		t.Skip("set RIGCTL_LIVE_ADDR to serve a fake rig for the real rigctl client")
	}
	s, _ := newTest()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	_ = s.ListenAndServe(ctx, addr)
}
