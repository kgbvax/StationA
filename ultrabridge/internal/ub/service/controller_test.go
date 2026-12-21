package service

import (
	"context"
	"testing"

	"ultrabridge/internal/ub/protocol"
	"ultrabridge/internal/ub/transport"
)

func TestBandName(t *testing.T) {
	cases := []struct {
		freq uint16
		want string
	}{
		{14175, "20m"},
		{18118, "17m"},
		{21225, "15m"},
		{24940, "12m"},
		{28850, "10m"},
		{51000, "6m"},
		{50000, "6m"},
		{53999, "6m"},
		{14350, "band-0"}, // upper edge is exclusive
	}
	for _, c := range cases {
		if got := bandName(c.freq, 0); got != c.want {
			t.Errorf("bandName(%d) = %q, want %q", c.freq, got, c.want)
		}
	}
}

// TestSetFrequencyDeadband verifies the RCU-06 is only told to retune when the commanded
// frequency differs from the current setting by at least freqDeadbandKHz. The mock records
// the last commanded frequency, so a suppressed command leaves it unchanged.
func TestSetFrequencyDeadband(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name     string
		delta    uint16 // change from the mock's current frequency
		wantSent bool   // whether the change-frequency command should reach the device
	}{
		{"within deadband by 1 kHz", 1, false},
		{"within deadband by 24 kHz", 24, false},
		{"exactly 25 kHz (at least)", 25, true},
		{"well beyond deadband", 500, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := NewController(transport.NewMock())
			if err := ctrl.Refresh(ctx); err != nil {
				t.Fatalf("initial refresh: %v", err)
			}
			cur := ctrl.State().FrequencyKHz
			target := cur + tc.delta

			if err := ctrl.SetFrequency(ctx, target, ctrl.State().ModeName); err != nil {
				t.Fatalf("SetFrequency: %v", err)
			}
			got := ctrl.State().FrequencyKHz // sendFrequency refreshes; a no-op leaves the old value
			if tc.wantSent {
				if got != target {
					t.Errorf("frequency = %d kHz, want %d (command should have been sent)", got, target)
				}
			} else {
				if got != cur {
					t.Errorf("frequency = %d kHz, want %d (command should have been suppressed by deadband)", got, cur)
				}
			}
		})
	}
}

// TestSetFrequencyUnknownCurrentSkipsDeadband verifies that when the current frequency is
// unknown (0 — before the first successful refresh), the deadband is not applied and the
// command always goes through even if it would otherwise fall inside the band.
func TestSetFrequencyUnknownCurrentSkipsDeadband(t *testing.T) {
	ctx := context.Background()
	ctrl := NewController(transport.NewMock()) // state.FrequencyKHz == 0, never refreshed

	// The mock defaults to 14000 kHz; asking for 14001 is within the deadband, but since
	// the controller does not yet know its frequency, the command must be sent.
	if err := ctrl.SetFrequency(ctx, 14001, "forward"); err != nil {
		t.Fatalf("SetFrequency: %v", err)
	}
	if got := ctrl.State().FrequencyKHz; got != 14001 {
		t.Errorf("frequency = %d kHz, want 14001 (deadband must be skipped when current is unknown)", got)
	}
}

// TestSetModeBypassesDeadband verifies a direction change at the current frequency still
// reaches the controller — the deadband suppresses retunes, not direction flips.
func TestSetModeBypassesDeadband(t *testing.T) {
	ctx := context.Background()
	ctrl := NewController(transport.NewMock())
	if err := ctrl.Refresh(ctx); err != nil {
		t.Fatalf("initial refresh: %v", err)
	}
	cur := ctrl.State().FrequencyKHz
	if cur == 0 {
		t.Fatal("precondition: current frequency should be known after refresh")
	}

	if err := ctrl.SetMode(ctx, "reverse"); err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	state := ctrl.State()
	if state.ModeName != "reverse" {
		t.Errorf("mode = %q, want reverse (direction change must not be suppressed by deadband)", state.ModeName)
	}
	if state.FrequencyKHz != cur {
		t.Errorf("frequency = %d kHz, want %d (direction change must keep the frequency)", state.FrequencyKHz, cur)
	}
}

// TestRetractedLatch verifies the bridge-side retract latch: set by a
// successful retract, kept across status refreshes (the RCU-06 reply has no retract flag),
// and cleared once a change-frequency command reaches the controller — including a
// retune within the deadband, which is not suppressed while retracted (an unlock must be
// able to re-extend at the same frequency).
func TestRetractedLatch(t *testing.T) {
	ctx := context.Background()
	ctrl := NewController(transport.NewMock())
	if err := ctrl.Refresh(ctx); err != nil {
		t.Fatalf("initial refresh: %v", err)
	}
	if ctrl.State().Retracted {
		t.Fatal("fresh controller must not report retracted")
	}
	if err := ctrl.Retract(ctx); err != nil {
		t.Fatalf("Retract: %v", err)
	}
	if !ctrl.State().Retracted {
		t.Fatal("retracted = false after a successful retract")
	}
	if err := ctrl.Refresh(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if !ctrl.State().Retracted {
		t.Fatal("a status refresh cleared the retract latch")
	}
	cur := ctrl.State().FrequencyKHz
	if err := ctrl.SetFrequency(ctx, cur, ctrl.State().ModeName); err != nil {
		t.Fatalf("SetFrequency (same freq while retracted): %v", err)
	}
	if ctrl.State().Retracted {
		t.Fatal("a same-frequency retune while retracted was swallowed by the deadband")
	}
	if err := ctrl.Retract(ctx); err != nil {
		t.Fatalf("Retract: %v", err)
	}
	if err := ctrl.SetMode(ctx, ctrl.State().ModeName); err != nil {
		t.Fatalf("SetMode: %v", err)
	}
	if ctrl.State().Retracted {
		t.Fatal("retracted = true after a direction command re-extended the elements")
	}
}

// TestOnChangeAfterAcceptedCommands verifies the post-command hook fires for retract and
// for a sent change-frequency (whatever the caller), and not for a deadband-suppressed one.
func TestOnChangeAfterAcceptedCommands(t *testing.T) {
	ctx := context.Background()
	ctrl := NewController(transport.NewMock())
	if err := ctrl.Refresh(ctx); err != nil {
		t.Fatalf("initial refresh: %v", err)
	}
	var got []State
	ctrl.SetOnChange(func(s State) { got = append(got, s) })

	if err := ctrl.Retract(ctx); err != nil {
		t.Fatalf("Retract: %v", err)
	}
	if len(got) != 1 || !got[0].Retracted {
		t.Fatalf("after retract: hook calls = %+v, want one with Retracted", got)
	}
	cur := ctrl.State().FrequencyKHz
	if err := ctrl.SetFrequency(ctx, cur+100, ctrl.State().ModeName); err != nil {
		t.Fatalf("SetFrequency: %v", err)
	}
	if len(got) != 2 || got[1].Retracted || got[1].FrequencyKHz != cur+100 {
		t.Fatalf("after retune: hook calls = %+v, want a second with the new freq, not retracted", got)
	}
	if err := ctrl.SetFrequency(ctx, cur+101, ctrl.State().ModeName); err != nil {
		t.Fatalf("SetFrequency (deadband): %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("a deadband-suppressed retune fired the hook (%d calls)", len(got))
	}
}

// TestSetFrequencyKeepsDirectionBeforeFirstRefresh covers a retained frequency /cmd
// that runs right after a restart, before the first Refresh: the device direction is
// reverse, the new controller does not know it yet. An empty mode ("keep current")
// must refresh first and keep reverse, not fall through to forward.
func TestSetFrequencyKeepsDirectionBeforeFirstRefresh(t *testing.T) {
	ctx := context.Background()
	dev := transport.NewMock()

	before := NewController(dev)
	if err := before.SetMode(ctx, "reverse"); err != nil {
		t.Fatalf("SetMode reverse: %v", err)
	}

	after := NewController(dev) // restarted bridge: State is empty, ModeName ""
	if got := after.State().ModeName; got != "" {
		t.Fatalf("precondition: ModeName = %q, want empty", got)
	}
	if err := after.SetFrequency(ctx, 21225, ""); err != nil {
		t.Fatalf("SetFrequency: %v", err)
	}
	state := after.State()
	if state.FrequencyKHz != 21225 {
		t.Errorf("frequency = %d kHz, want 21225", state.FrequencyKHz)
	}
	if state.ModeName != "reverse" {
		t.Errorf("direction = %q, want reverse (empty mode must keep the current direction)", state.ModeName)
	}
}

// TestSetFrequencyRefusedWhenDirectionUnknown: before the first Refresh an empty
// mode must be refused, and no change-frequency sent, when the direction cannot
// be learned: the RCU-06 is unreachable, or it reports an unknown orientation.
// It must never fall through to forward.
func TestSetFrequencyRefusedWhenDirectionUnknown(t *testing.T) {
	for _, tc := range []struct {
		name               string
		offline, badOrient bool
	}{
		{"offline", true, false},
		{"unknown orientation", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := newScriptDev()
			dev.offline, dev.badOrient = tc.offline, tc.badOrient
			c := NewController(dev)
			if err := c.SetFrequency(context.Background(), 21225, ""); err == nil {
				t.Fatal("SetFrequency with unknown direction: got nil error, want refusal")
			}
			if n := dev.count(protocol.CmdChangeFrequency); n != 0 {
				t.Fatalf("change-frequency sent %d times, want 0", n)
			}
		})
	}
}
