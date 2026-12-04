package mqtt

import (
	"encoding/json"
	"testing"
	"time"
)

// --- startup gate (cmdPending) tests -----------------------------------------
//
// A restart in manual must not move the antenna: the retained radio/state replay
// arrives before this slot's retained {"request":"manual"}, and an auto decision
// made in between switched ports live (2026-12-04).

func cmdMsg(payload string) fakeMessage {
	return fakeMessage{topic: "muehle/hf/antenna-select/cmd", payload: []byte(payload)}
}

// gatedClient is idleClient in the state subscribeAll leaves it: gate closed.
func gatedClient(t *testing.T) (c *Client, antSwitchCmds func() []recordedMsg, drain func(), cancel func()) {
	t.Helper()
	c, antSwitchCmds, drain, cancel = idleClient(t, time.Hour)
	c.cmdPending = true
	c.cmdGen = 1
	return c, antSwitchCmds, drain, cancel
}

func TestStartupInManualDoesNotMoveAntenna(t *testing.T) {
	c, antSwitchCmds, drain, cancel := gatedClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	if got := antSwitchCmds(); len(got) != 0 {
		t.Fatalf("select emitted before the retained /cmd was known: %d cmds", len(got))
	}
	c.onOperatorCmd(nil, cmdMsg(`{"request":"manual"}`))
	drain()
	// A late settle timer must not reopen into an auto decision either.
	c.settleCmd(1)
	drain()
	if got := antSwitchCmds(); len(got) != 0 {
		t.Fatalf("select emitted in manual after restart: %d cmds", len(got))
	}
	c.mu.Lock()
	mode := c.lastDecision.Mode
	c.mu.Unlock()
	if mode != "manual" {
		t.Errorf("first published mode = %q, want manual", mode)
	}
}

func TestStartupWithoutRetainedCmdDecidesAfterWindow(t *testing.T) {
	c, antSwitchCmds, drain, cancel := gatedClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	drain()
	if got := antSwitchCmds(); len(got) != 0 {
		t.Fatalf("select emitted inside the settle window: %d cmds", len(got))
	}
	c.settleCmd(1)
	drain()
	got := antSwitchCmds()
	if len(got) != 1 {
		t.Fatalf("want one select after the window, got %d", len(got))
	}
	var p struct {
		Select string `json:"select"`
	}
	if err := json.Unmarshal(got[0].payload, &p); err != nil || p.Select != "port4" {
		t.Errorf("select = %q (err %v), want port4", p.Select, err)
	}
}

func TestStartupRetainedHoldAppliesFirst(t *testing.T) {
	c, antSwitchCmds, drain, cancel := gatedClient(t)
	defer cancel()
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	c.onOperatorCmd(nil, cmdMsg(`{"request":"port1"}`))
	drain()
	got := antSwitchCmds()
	if len(got) != 1 {
		t.Fatalf("want exactly one select (the hold), got %d", len(got))
	}
	var p struct {
		Select string `json:"select"`
	}
	_ = json.Unmarshal(got[0].payload, &p)
	if p.Select != "port1" {
		t.Errorf("select = %q, want port1 (the held port, never the auto port4 first)", p.Select)
	}
}

func TestStaleSettleTimerIgnored(t *testing.T) {
	c, antSwitchCmds, drain, cancel := gatedClient(t)
	defer cancel()
	c.cmdGen = 2 // a reconnect after the timer of connect 1 was armed
	c.onRadioStatus(nil, radioStatusMsg(true))
	c.onRadioState(nil, radioStateMsg(true, "20m"))
	c.settleCmd(1)
	drain()
	if got := antSwitchCmds(); len(got) != 0 {
		t.Fatalf("a stale settle timer opened the gate: %d cmds", len(got))
	}
}
