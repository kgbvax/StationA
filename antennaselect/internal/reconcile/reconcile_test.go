package reconcile

import (
	"testing"

	"antennaselect/internal/config"
)

func testConfig() config.Config {
	return config.Config{
		Location: "bauwagen",
		Host:     "shari",
		MQTT:     config.MQTT{Site: "muehle", Station: "hf", Slot: "antenna-select"},
		WiringMap: map[string]string{
			"port1": "dummy-load",
			"port4": "ultrabeam",
			"port6": "fan-dipole",
			"off":   "grounded",
		},
		BandPolicy: config.BandPolicy{
			Bands: map[string][]string{
				"ultrabeam":  {"6m", "10m", "12m", "15m", "17m", "20m"},
				"fan-dipole": {"30m", "40m", "60m", "80m"},
			},
			Fallback: "fan-dipole",
		},
		BandFollow: config.BandFollow{Resource: "ultrabeam", Slot: "ant-ctrl"},
	}
}

func TestResolveAutoBandPolicy(t *testing.T) {
	r := New(testConfig())
	cases := []struct {
		band string
		want string
	}{
		{"20m", "port4"}, // ultrabeam
		{"17m", "port4"},
		{"6m", "port4"},
		{"40m", "port6"}, // fan-dipole
		{"80m", "port6"},
		{"160m", "port6"}, // unmatched -> fallback fan-dipole
		{"gen", "port6"},  // out-of-band marker, unmatched -> fallback (wideband resource)
		{"", ""},          // empty band -> hold last, NOT fallback (transient/reconnect)
	}
	for _, tc := range cases {
		d := r.Resolve(Inputs{RadioOnline: true, RadioBand: tc.band, StationActivity: "active"})
		if d.Target != tc.want || d.Source != SourceAuto {
			t.Errorf("band %q: got target=%q source=%q, want target=%q source=auto", tc.band, d.Target, d.Source, tc.want)
		}
		if d.Mode != ModeAuto {
			t.Errorf("band %q: mode=%q, want auto", tc.band, d.Mode)
		}
	}
}

func TestResolveOperatorHold(t *testing.T) {
	r := New(testConfig())
	// An operator hold on port1 wins over the auto band policy (which would pick port4 for 20m).
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", OperatorRequest: "port1"})
	if d.Target != "port1" || d.Source != SourceOperator || d.Mode != ModeManual {
		t.Errorf("operator hold: got %+v, want target=port1 source=operator mode=manual", d)
	}
	// "auto" releases the hold and returns to band policy.
	d = r.Resolve(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", OperatorRequest: "auto"})
	if d.Target != "port4" || d.Source != SourceAuto || d.Mode != ModeAuto {
		t.Errorf("hold released: got %+v, want target=port4 source=auto mode=auto", d)
	}
}

func TestResolveIdleOverridesOperator(t *testing.T) {
	r := New(testConfig())
	// Station inactive forces off and overrides an operator hold (walk-away safety, §10).
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "inactive", OperatorRequest: "port4"})
	if d.Target != PortOff || d.Source != SourceIdle {
		t.Errorf("idle override: got %+v, want target=off source=idle", d)
	}
	// Mode still reflects that a hold is active (manual), even though idle won the target.
	if d.Mode != ModeManual {
		t.Errorf("idle with hold: mode=%q, want manual", d.Mode)
	}
}

func TestResolveManualStandDown(t *testing.T) {
	r := New(testConfig())
	// "manual" is a stand-down, not a port: the reconciler resolves nothing and
	// holds — even when the radio is online with a known band that the auto tier
	// would happily serve (20m -> port4).
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", OperatorRequest: RequestManual})
	if d.Target != "" || d.Source != SourceOperator || d.Mode != ModeManual {
		t.Errorf("manual stand-down: got %+v, want target=\"\" source=operator mode=manual", d)
	}
}

func TestResolveManualBeatsIdle(t *testing.T) {
	r := New(testConfig())
	// Idle grounding is itself an automatic move, so an explicit manual
	// stand-down outranks it (hard requirement: in manual the antenna is never
	// moved automatically). Grounding while in manual is the operator's own
	// explicit "off" request.
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "inactive", OperatorRequest: RequestManual})
	if d.Target != "" || d.Source != SourceOperator || d.Mode != ModeManual {
		t.Errorf("manual vs idle: got %+v, want target=\"\" source=operator mode=manual", d)
	}
}

func TestResolveIdleStillOverridesPortHold(t *testing.T) {
	r := New(testConfig())
	// The manual carve-out must not weaken walk-away safety for plain port
	// holds: idle still forces off over an operator port hold (§10).
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "inactive", OperatorRequest: "port4"})
	if d.Target != PortOff || d.Source != SourceIdle {
		t.Errorf("idle over port hold: got %+v, want target=off source=idle", d)
	}
}

func TestResolveUnknownActivityIsActive(t *testing.T) {
	r := New(testConfig())
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: ""})
	if d.Target != "port6" || d.Source != SourceAuto {
		t.Errorf("unknown activity should behave as active: got %+v", d)
	}
}

func TestResolveRadioOfflineHoldsLast(t *testing.T) {
	r := New(testConfig())
	// Radio offline: auto cannot resolve, target empty -> hold last selection (§10).
	d := r.Resolve(Inputs{RadioOnline: false, RadioBand: "20m", StationActivity: "active"})
	if d.Target != "" {
		t.Errorf("radio offline: target=%q, want empty (hold last)", d.Target)
	}
	// But an operator hold still asserts even with the radio offline.
	d = r.Resolve(Inputs{RadioOnline: false, StationActivity: "active", OperatorRequest: "port1"})
	if d.Target != "port1" || d.Source != SourceOperator {
		t.Errorf("offline + hold: got %+v, want target=port1 source=operator", d)
	}
}

// TestResolveEmptyBandHoldsNotFallback is the regression guard for the antennaselect
// half of the flexbridge frequency-chatter audit. flexbridge republishes /state with
// band="" (and device_online=false) during its reconnect Reset. The old code resolved
// band="" to the fallback resource via portForBand, so the antenna chattered to the
// fallback and back on every reconnect. An empty band is a transient "no slice reported
// yet" state, not a tuning intent: hold the last selection instead. A known-but-unmatched
// band (160m, gen) still reaches the fallback — only the empty case holds.
func TestResolveEmptyBandHoldsNotFallback(t *testing.T) {
	r := New(testConfig())
	// "" and "unknown" are flexbridge's no-information states (reconnect Reset, a
	// panadapter re-created at 0 Hz): hold the last selection. Resolving "unknown" to
	// the fallback flipped the antenna to port6 and back on every reconnect (2026-10-10).
	for _, band := range []string{"", "unknown"} {
		d := r.Resolve(Inputs{RadioOnline: true, RadioBand: band, StationActivity: "active"})
		if d.Target != "" {
			t.Errorf("band %q: target=%q, want empty (hold last, not fallback)", band, d.Target)
		}
		if d.Source != SourceAuto {
			t.Errorf("band %q: source=%q, want auto", band, d.Source)
		}
	}
	// Known-but-unmatched bands still use the fallback — the fix must not regress that.
	for _, band := range []string{"160m", "gen"} {
		d := r.Resolve(Inputs{RadioOnline: true, RadioBand: band, StationActivity: "active"})
		if d.Target != "port6" {
			t.Errorf("band %q: target=%q, want port6 (fallback still applies to non-empty unmatched)", band, d.Target)
		}
	}
}

func TestNextEmitsSelectInRX(t *testing.T) {
	r := New(testConfig())
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port1"})
	if act.SelectPort != "port4" {
		t.Errorf("expected select port4 in RX, got %q", act.SelectPort)
	}
	if act.DeferredForTX {
		t.Error("should not be deferred in RX")
	}
}

func TestNextDefersSelectDuringTX(t *testing.T) {
	r := New(testConfig())
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", RadioTX: TXTransmit, SwitchSelected: "port1"})
	if act.SelectPort != "" {
		t.Errorf("must not emit select during TX (cold-switch), got %q", act.SelectPort)
	}
	if !act.DeferredForTX {
		t.Error("expected DeferredForTX during TX")
	}
}

func TestNextNoSelectWhenAlreadyOnTarget(t *testing.T) {
	r := New(testConfig())
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.SelectPort != "" {
		t.Errorf("no select expected when already on target, got %q", act.SelectPort)
	}
}

func TestNextNoSelectOnFrequencyChangeWithinBand(t *testing.T) {
	r := New(testConfig())
	// Switch already on the resolved target for 20m.
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", RadioFreqHz: 14_000_000, StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.SelectPort != "" {
		t.Fatalf("baseline: already on target, got select %q", act.SelectPort)
	}
	// Same band, different frequency: still should not command a port change.
	act = r.Next(Inputs{RadioOnline: true, RadioBand: "20m", RadioFreqHz: 14_200_000, StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.SelectPort != "" {
		t.Errorf("frequency change within same band should not emit select, got %q", act.SelectPort)
	}
}

func TestNextBandFollowOnlyWhenFollowedResourceSelected(t *testing.T) {
	r := New(testConfig())
	// Followed resource (ultrabeam, 20m -> port4) selected: band-follow pushes the frequency.
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", RadioFreqHz: 14175000, StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.FollowFreqHz != 14175000 {
		t.Errorf("expected band-follow freq 14175000, got %d", act.FollowFreqHz)
	}
	// Fan-dipole selected (40m -> port6): no band-follow.
	act = r.Next(Inputs{RadioOnline: true, RadioBand: "40m", RadioFreqHz: 7100000, StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port6"})
	if act.FollowFreqHz != 0 {
		t.Errorf("no band-follow expected when fan-dipole selected, got %d", act.FollowFreqHz)
	}
}

func TestNextBandFollowDisabledWhenNoResourceConfigured(t *testing.T) {
	cfg := testConfig()
	cfg.BandFollow = config.BandFollow{Slot: "ant-ctrl"} // no resource -> disabled
	r := New(cfg)
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", RadioFreqHz: 14175000, StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.FollowFreqHz != 0 {
		t.Errorf("band-follow disabled: expected no follow, got %d", act.FollowFreqHz)
	}
}

func TestNextNoActionsWhenUnresolvable(t *testing.T) {
	r := New(testConfig())
	act := r.Next(Inputs{RadioOnline: false, StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port1"})
	if act.SelectPort != "" || act.DeferredForTX || act.FollowFreqHz != 0 {
		t.Errorf("unresolvable state should yield no actions, got %+v", act)
	}
}

// paFollowCfg is testConfig with the PA band-follow binding enabled (slot pa). testConfig
// alone leaves PAFollow disabled, so existing tests don't suddenly emit SetBand.
func paFollowCfg() config.Config {
	cfg := testConfig()
	cfg.PAFollow = config.PAFollow{Enabled: true, Slot: "pa"}
	return cfg
}

func TestNextPAFollowEmitsBandWhenRadioOnline(t *testing.T) {
	r := New(paFollowCfg())
	// PA follow is NOT gated on antenna selection: it fires for any selected port (here
	// the fan-dipole on port6, not the followed ultrabeam) while the radio is online + band known.
	for _, selected := range []string{"port1", "port4", "port6", "off"} {
		act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active",
			RadioTX: TXReceive, SwitchSelected: selected})
		if act.SetBand != "20m" {
			t.Errorf("selected=%s: expected SetBand=20m, got %q", selected, act.SetBand)
		}
	}
}

func TestNextPAFollowGatesOnRadioOnline(t *testing.T) {
	r := New(paFollowCfg())
	// Radio offline: never trust radio state (§10) — no SetBand, even with a band present.
	act := r.Next(Inputs{RadioOnline: false, RadioBand: "20m", StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.SetBand != "" {
		t.Errorf("radio offline: expected no SetBand, got %q", act.SetBand)
	}
}

func TestNextPAFollowGatesOnBandKnown(t *testing.T) {
	r := New(paFollowCfg())
	// Band empty/unknown: nothing to push. "gen" neither — the amp has no such band and
	// rejects it (acom logged `unknown band "unknown"` on every radio reconnect).
	for _, band := range []string{"", "unknown", "gen"} {
		act := r.Next(Inputs{RadioOnline: true, RadioBand: band, StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
		if act.SetBand != "" {
			t.Errorf("band %q: expected no SetBand, got %q", band, act.SetBand)
		}
	}
}

func TestNextPAFollowDisabled(t *testing.T) {
	// testConfig leaves PAFollow disabled — the default. No SetBand even when online + known.
	r := New(testConfig())
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.SetBand != "" {
		t.Errorf("PAFollow disabled: expected no SetBand, got %q", act.SetBand)
	}
}

func TestNextPAFollowNoTXGate(t *testing.T) {
	r := New(paFollowCfg())
	// PA band-follow has NO TX gate (hot-switch protection is hardware): it still emits
	// during TX, unlike the ant-switch SelectPort which defers (cold-switch, §6). The
	// switch is off port4 (the 20m target) so a select IS pending and defers; the PA band
	// emits regardless.
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", RadioTX: TXTransmit, SwitchSelected: "port1"})
	if act.SetBand != "20m" {
		t.Errorf("PA follow during TX: expected SetBand=20m (no TX gate), got %q", act.SetBand)
	}
	if !act.DeferredForTX {
		t.Error("ant-switch select should still defer during TX (cold-switch)")
	}
}

// manualCfg is testConfig with every follow binding enabled, so the manual
// stand-down test proves suppression of all of them at once.
func manualCfg() config.Config {
	cfg := paFollowCfg()
	cfg.TunerFollow = config.TunerFollow{
		Enabled:  true,
		Slot:     "tuner",
		Resource: "fan-dipole",
		ATUBands: []string{"30m", "60m", "80m", "160m"},
	}
	return cfg
}

// TestNextManualStandDownSuppressesAllBindings is the regression guard for the
// hard station requirement that a manual stand-down never moves the antenna
// automatically — and for the 2026-09-23 incident where a console "manual"
// mode request became a phantom-port operator hold that silently overrode auto
// selection. With the stand-down active the reconciler resolves no target and
// emits nothing at all: no select, no band-follow, no PA set_band, no tuner
// set_inline. The same inputs without the stand-down emit every one of those.
func TestNextManualStandDownSuppressesAllBindings(t *testing.T) {
	r := New(manualCfg())
	base := Inputs{
		RadioOnline:     true,
		RadioBand:       "20m", // ultrabeam: auto target port4, band-follow fires
		RadioFreqHz:     14261050,
		RadioTX:         TXReceive,
		StationActivity: "active",
		SwitchSelected:  "port1", // differs from the auto target -> a select is pending
	}

	// Contrast: without the stand-down, every action fires (SetInline is a
	// bypass emit on a resonant band — still an emit).
	act := r.Next(base)
	if act.SelectPort != "port4" || act.FollowFreqHz != base.RadioFreqHz || act.SetBand != "20m" || act.SetInline == nil || *act.SetInline {
		t.Errorf("contrast (no hold): expected select=port4 follow=%d setband=20m setinline=false, got %+v", base.RadioFreqHz, act)
	}

	// With the stand-down: the reconciler is silent.
	in := base
	in.OperatorRequest = RequestManual
	act = r.Next(in)
	if act.SelectPort != "" || act.FollowFreqHz != 0 || act.SetBand != "" || act.SetInline != nil || act.DeferredForTX {
		t.Errorf("manual stand-down: expected no actions at all, got %+v", act)
	}
	if act.Decision.Mode != ModeManual || act.Decision.Target != "" || act.Decision.Source != SourceOperator {
		t.Errorf("manual stand-down decision: got %+v, want mode=manual target=\"\" source=operator", act.Decision)
	}
}

// tunerFollowCfg is testConfig with the tuner in-line binding enabled (resource fan-dipole,
// atu_bands 30/60/80/160m, slot tuner). testConfig alone leaves TunerFollow disabled.
func tunerFollowCfg() config.Config {
	cfg := testConfig()
	cfg.TunerFollow = config.TunerFollow{
		Enabled:  true,
		Slot:     "tuner",
		Resource: "fan-dipole",
		ATUBands: []string{"30m", "60m", "80m", "160m"},
	}
	return cfg
}

func TestNextTunerFollowEngagesOnNonResonantBand(t *testing.T) {
	r := New(tunerFollowCfg())
	// Fan-dipole selected (port6) on a non-resonant ATU band -> ATU in line.
	for _, band := range []string{"30m", "60m", "80m", "160m"} {
		act := r.Next(Inputs{RadioOnline: true, RadioBand: band, StationActivity: "active",
			RadioTX: TXReceive, SwitchSelected: "port6"})
		if act.SetInline == nil || *act.SetInline != true {
			t.Errorf("band %s: expected SetInline=true, got %v", band, act.SetInline)
		}
	}
}

func TestNextTunerFollowBypassesOnResonantBand(t *testing.T) {
	r := New(tunerFollowCfg())
	// Fan-dipole selected (port6) on a resonant band (40m is wired, not in atu_bands) -> bypass.
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port6"})
	if act.SetInline == nil || *act.SetInline != false {
		t.Errorf("40m: expected SetInline=false (bypass), got %v", act.SetInline)
	}
}

func TestNextTunerFollowBypassesWhenOtherResourceSelected(t *testing.T) {
	r := New(tunerFollowCfg())
	// Ultrabeam (port4) selected on 20m — not the tuner's resource. ATU must drop out of line
	// (bypass), so leaving a non-resonant band doesn't leave the ATU engaged.
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.SetInline == nil || *act.SetInline != false {
		t.Errorf("ultrabeam selected: expected SetInline=false (bypass), got %v", act.SetInline)
	}
	// Even a non-resonant band routes to the fallback fan-dipole when unmatched — but the
	// ultrabeam is the selected resource here, so the ATU stays bypassed.
	act = r.Next(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port4"})
	if act.SetInline == nil || *act.SetInline != false {
		t.Errorf("ultrabeam selected on resonant band: expected bypass, got %v", act.SetInline)
	}
}

func TestNextTunerFollowGatesOnRadioOnline(t *testing.T) {
	r := New(tunerFollowCfg())
	// Radio offline: never trust radio state (§10) — no SetInline, even with a band present.
	act := r.Next(Inputs{RadioOnline: false, RadioBand: "30m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port6"})
	if act.SetInline != nil {
		t.Errorf("radio offline: expected no SetInline, got %v", *act.SetInline)
	}
}

func TestNextTunerFollowGatesOnBandKnown(t *testing.T) {
	r := New(tunerFollowCfg())
	// Band empty/unknown: nothing to push.
	for _, band := range []string{"", "unknown"} {
		act := r.Next(Inputs{RadioOnline: true, RadioBand: band, StationActivity: "active",
			RadioTX: TXReceive, SwitchSelected: "port6"})
		if act.SetInline != nil {
			t.Errorf("band %q: expected no SetInline, got %v", band, *act.SetInline)
		}
	}
}

func TestNextTunerFollowDisabled(t *testing.T) {
	// testConfig leaves TunerFollow disabled — the default. No SetInline even when on a
	// non-resonant band with the resource selected.
	r := New(testConfig())
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "30m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port6"})
	if act.SetInline != nil {
		t.Errorf("TunerFollow disabled: expected no SetInline, got %v", *act.SetInline)
	}
}

func TestNextTunerFollowDedupStable(t *testing.T) {
	r := New(tunerFollowCfg())
	// Re-resolving the same state yields the same intent value (the dedup is the mqtt
	// layer's job, but the reconciler must keep emitting the same bool, not flip-flop).
	first := r.Next(Inputs{RadioOnline: true, RadioBand: "30m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port6"})
	second := r.Next(Inputs{RadioOnline: true, RadioBand: "30m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port6"})
	if first.SetInline == nil || second.SetInline == nil {
		t.Fatal("expected non-nil SetInline on both resolves")
	}
	if *first.SetInline != *second.SetInline {
		t.Errorf("SetInline flipped across identical resolves: %v -> %v", *first.SetInline, *second.SetInline)
	}
}

// --- antenna-mode lock tier (hf/ant-mode storm/maintenance) -----------------

// TestResolveLockTier: a grounding lock resolves off with source lock above
// every other tier — the manual stand-down included (station decision: the
// storm grounds even when the operator owns the switch) — and keeps the
// derived mode (manual iff a hold is active).
func TestResolveLockTier(t *testing.T) {
	r := New(testConfig())
	cases := []struct {
		name     string
		in       Inputs
		wantMode string
	}{
		{"auto", Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active"}, ModeAuto},
		{"manual stand-down", Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", OperatorRequest: RequestManual}, ModeManual},
		{"idle", Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "inactive"}, ModeAuto},
		{"idle and manual", Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "inactive", OperatorRequest: RequestManual}, ModeManual},
		{"port hold", Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: "active", OperatorRequest: "port4"}, ModeManual},
		{"radio offline", Inputs{RadioOnline: false, StationActivity: "active"}, ModeAuto},
	}
	for _, tc := range cases {
		in := tc.in
		in.Locked, in.LockGround = true, true
		d := r.Resolve(in)
		if d.Target != PortOff || d.Source != SourceLock || d.Mode != tc.wantMode {
			t.Errorf("%s: got %+v, want target=off source=lock mode=%s", tc.name, d, tc.wantMode)
		}
	}
}

// TestResolveLockBeforeGroundHolds: antmode builds the lock up ground-first, so
// a lock without ground yet (or a locked mode without a lock object) resolves
// nothing — hold the last selection — yet still owns the source, so neither
// the auto tier nor the idle tier moves the switch under it.
func TestResolveLockBeforeGroundHolds(t *testing.T) {
	r := New(testConfig())
	for _, activity := range []string{"active", "inactive"} {
		d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "20m", StationActivity: activity, Locked: true})
		if d.Target != "" || d.Source != SourceLock {
			t.Errorf("activity %s: got %+v, want target=\"\" source=lock", activity, d)
		}
	}
}

// TestNextLockSuppressesFollow: under the lock the reconciler grounds the
// switch and emits no ant-ctrl band-follow and no tuner follow; the PA
// band-follow continues (band memory only, PA unarmed behind the grounded
// switch). In manual the lock still grounds but nothing else fires.
func TestNextLockSuppressesFollow(t *testing.T) {
	r := New(manualCfg())
	base := Inputs{
		RadioOnline:     true,
		RadioBand:       "20m", // ultrabeam: band-follow would fire
		RadioFreqHz:     14261050,
		RadioTX:         TXReceive,
		StationActivity: "active",
		SwitchSelected:  "port4",
		Locked:          true,
		LockGround:      true,
	}
	act := r.Next(base)
	if act.SelectPort != PortOff || act.FollowFreqHz != 0 || act.SetInline != nil {
		t.Errorf("locked: want select=off, no band-follow, no tuner follow; got %+v", act)
	}
	if act.SetBand != "20m" {
		t.Errorf("locked: PA band-follow should continue, got SetBand=%q", act.SetBand)
	}
	if act.Decision.Source != SourceLock {
		t.Errorf("locked: source=%q, want lock", act.Decision.Source)
	}

	// Locked on 80m (fan-dipole, an ATU band): unlocked the tuner would engage
	// in-line — under the lock it must stay silent too.
	in := base
	in.RadioBand, in.RadioFreqHz, in.SwitchSelected = "80m", 3700000, "port6"
	if act := r.Next(in); act.SetInline != nil || act.FollowFreqHz != 0 {
		t.Errorf("locked on 80m: want no tuner/band follow, got %+v", act)
	}

	// Lock + manual stand-down: the lock grounds; manual still silences every
	// follow binding, the PA included.
	in = base
	in.OperatorRequest = RequestManual
	act = r.Next(in)
	if act.SelectPort != PortOff || act.FollowFreqHz != 0 || act.SetBand != "" || act.SetInline != nil {
		t.Errorf("locked + manual: want only select=off, got %+v", act)
	}

	// Already grounded: no select, still no follow.
	in = base
	in.SwitchSelected = PortOff
	if act := r.Next(in); act.SelectPort != "" || act.FollowFreqHz != 0 {
		t.Errorf("locked + grounded: want no select/follow, got %+v", act)
	}

	// Grounding under TX defers (cold-switch discipline holds for the lock too).
	in = base
	in.RadioTX = TXTransmit
	if act := r.Next(in); act.SelectPort != "" || !act.DeferredForTX {
		t.Errorf("locked during TX: want deferred select, got %+v", act)
	}

	// Lock not yet grounding: hold, no follow.
	in = base
	in.LockGround = false
	if act := r.Next(in); act.SelectPort != "" || act.FollowFreqHz != 0 || act.SetInline != nil {
		t.Errorf("locked without ground: want no select/follow, got %+v", act)
	}
}

// TestNextUnlockResumesLadder: when the lock ends the normal ladder resumes —
// auto selects and follows again; a manual stand-down is silent again.
func TestNextUnlockResumesLadder(t *testing.T) {
	r := New(manualCfg())
	in := Inputs{
		RadioOnline: true, RadioBand: "20m", RadioFreqHz: 14261050, RadioTX: TXReceive,
		StationActivity: "active", SwitchSelected: PortOff,
	}
	act := r.Next(in)
	if act.SelectPort != "port4" || act.FollowFreqHz != 14261050 || act.Decision.Source != SourceAuto || act.SetInline == nil {
		t.Errorf("unlocked auto: want select=port4 follow + tuner emit source=auto, got %+v", act)
	}
	in.OperatorRequest = RequestManual
	act = r.Next(in)
	if act.SelectPort != "" || act.FollowFreqHz != 0 || act.Decision.Source != SourceOperator {
		t.Errorf("unlocked manual: want stand-down, got %+v", act)
	}
	in.OperatorRequest = ""
	in.StationActivity = "inactive"
	if act := r.Next(in); act.Decision.Source != SourceIdle || act.FollowFreqHz != 0 {
		t.Errorf("unlocked idle: want source=idle no follow, got %+v", act)
	}
}

// verticalConfig is the Mühle layout since the 40 m vertical arrived: port3 is the
// vertical (40 m default), the fan-dipole on port6 is the 40 m alternate.
func verticalConfig() config.Config {
	cfg := testConfig()
	cfg.WiringMap["port3"] = "vertical"
	cfg.BandPolicy.Bands = map[string][]string{
		"ultrabeam":  {"6m", "10m", "12m", "15m", "17m", "20m"},
		"vertical":   {"40m"},
		"fan-dipole": {"30m", "60m", "80m"},
	}
	cfg.BandPolicy.Alternates = map[string][]string{"40m": {"fan-dipole"}}
	return cfg
}

func TestOptions(t *testing.T) {
	r := New(verticalConfig())
	if got := r.Options("40m"); len(got) != 2 || got[0] != "port3" || got[1] != "port6" {
		t.Errorf("Options(40m) = %v, want [port3 port6]", got)
	}
	for _, band := range []string{"20m", "80m", "", "unknown"} {
		if got := r.Options(band); got != nil {
			t.Errorf("Options(%q) = %v, want nil", band, got)
		}
	}
	// An alternate that resolves to the default port is no choice.
	cfg := verticalConfig()
	cfg.BandPolicy.Alternates = map[string][]string{"40m": {"vertical"}}
	if got := New(cfg).Options("40m"); got != nil {
		t.Errorf("Options with self-alternate = %v, want nil", got)
	}
}

func TestResolveBandChoice(t *testing.T) {
	r := New(verticalConfig())
	choice := map[string]string{"40m": "port6"}
	cases := []struct {
		band   string
		choice map[string]string
		want   string
	}{
		{"40m", nil, "port3"},                               // default: vertical
		{"40m", choice, "port6"},                            // operator chose the fan dipole
		{"20m", choice, "port4"},                            // the 40 m choice never leaks to 20 m
		{"80m", choice, "port6"},                            // fan dipole by policy
		{"40m", map[string]string{"40m": "port4"}, "port3"}, // not an option -> default
		{"40m", map[string]string{"40m": "port3"}, "port3"},
	}
	for _, tc := range cases {
		d := r.Resolve(Inputs{RadioOnline: true, RadioBand: tc.band, StationActivity: "active", BandChoice: tc.choice})
		if d.Target != tc.want || d.Source != SourceAuto {
			t.Errorf("band %q choice %v: target=%q source=%q, want %q auto", tc.band, tc.choice, d.Target, d.Source, tc.want)
		}
	}
	// A port hold still outranks the choice.
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: "active", BandChoice: choice, OperatorRequest: "port1"})
	if d.Target != "port1" || d.Source != SourceOperator {
		t.Errorf("hold vs choice: got %+v, want port1 operator", d)
	}
}

func TestNextTunerBypassOnVertical(t *testing.T) {
	cfg := verticalConfig()
	cfg.TunerFollow = config.TunerFollow{Enabled: true, Slot: "tuner", Resource: "fan-dipole", ATUBands: []string{"30m", "60m", "80m", "160m"}}
	r := New(cfg)
	for _, choice := range []map[string]string{nil, {"40m": "port6"}} {
		act := r.Next(Inputs{RadioOnline: true, RadioBand: "40m", RadioFreqHz: 7074000, RadioTX: TXReceive, StationActivity: "active", BandChoice: choice})
		if act.SetInline == nil || *act.SetInline {
			t.Errorf("40m choice %v: SetInline = %v, want bypass", choice, act.SetInline)
		}
	}
}

// Mühle 30m: the vertical is the default, the fan dipole the alternate, and the ATU
// is in line with either antenna (tuner_follow resource + resources).
func vertical30mCfg() config.Config {
	cfg := tunerFollowCfg()
	cfg.WiringMap["port3"] = "vertical"
	cfg.BandPolicy.Bands = map[string][]string{
		"ultrabeam":  {"6m", "10m", "12m", "15m", "17m", "20m"},
		"vertical":   {"30m", "40m"},
		"fan-dipole": {"60m", "80m"},
	}
	cfg.BandPolicy.Alternates = map[string][]string{"30m": {"fan-dipole"}, "40m": {"fan-dipole"}}
	cfg.TunerFollow.Resources = []string{"vertical"}
	return cfg
}

func TestResolve30mDefaultsToVertical(t *testing.T) {
	r := New(vertical30mCfg())
	d := r.Resolve(Inputs{RadioOnline: true, RadioBand: "30m", StationActivity: "active"})
	if d.Target != "port3" || d.Source != SourceAuto {
		t.Errorf("30m: got target=%q source=%q, want port3 auto", d.Target, d.Source)
	}
}

func TestNextTunerFollowInLineOn30mWithEitherAntenna(t *testing.T) {
	r := New(vertical30mCfg())
	for _, port := range []string{"port3", "port6"} {
		act := r.Next(Inputs{RadioOnline: true, RadioBand: "30m", StationActivity: "active",
			RadioTX: TXReceive, SwitchSelected: port, BandChoice: map[string]string{"30m": port}})
		if act.SetInline == nil || !*act.SetInline {
			t.Errorf("30m on %s: expected SetInline=true, got %v", port, act.SetInline)
		}
	}
}

func TestNextTunerFollowBypassesVerticalOn40m(t *testing.T) {
	r := New(vertical30mCfg())
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port3"})
	if act.SetInline == nil || *act.SetInline {
		t.Errorf("40m on the vertical: expected SetInline=false (bypass), got %v", act.SetInline)
	}
}

// Mühle 40m: the fan dipole needs the ATU (resource_bands adds 40m for it), the vertical
// does not (it keeps atu_bands, without 40m).
func TestNextTunerFollowInLineFanDipoleOn40mOnly(t *testing.T) {
	cfg := vertical30mCfg()
	cfg.TunerFollow.ResourceBands = map[string][]string{"fan-dipole": {"30m", "40m", "60m", "80m", "160m"}}
	r := New(cfg)
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port6", BandChoice: map[string]string{"40m": "port6"}})
	if act.SetInline == nil || !*act.SetInline {
		t.Errorf("40m on the fan dipole: expected SetInline=true, got %v", act.SetInline)
	}
	act = r.Next(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port3"})
	if act.SetInline == nil || *act.SetInline {
		t.Errorf("40m on the vertical: expected SetInline=false (bypass), got %v", act.SetInline)
	}
	act = r.Next(Inputs{RadioOnline: true, RadioBand: "30m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port3"})
	if act.SetInline == nil || !*act.SetInline {
		t.Errorf("30m on the vertical: expected SetInline=true, got %v", act.SetInline)
	}
}

// The in-line intent waits for RX: the TGXL may ignore a bypass under TX, and the
// switch port change waits for RX too (cold-switch).
func TestNextTunerFollowWithheldDuringTX(t *testing.T) {
	r := New(vertical30mCfg())
	act := r.Next(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: "active",
		RadioTX: TXTransmit, SwitchSelected: "port6"})
	if act.SetInline != nil {
		t.Errorf("during TX: expected no SetInline, got %v", *act.SetInline)
	}
	if !act.DeferredForTX {
		t.Error("during TX: expected the port change to port3 deferred")
	}
	act = r.Next(Inputs{RadioOnline: true, RadioBand: "40m", StationActivity: "active",
		RadioTX: TXReceive, SwitchSelected: "port6"})
	if act.SetInline == nil || *act.SetInline {
		t.Errorf("after TX: expected SetInline=false, got %v", act.SetInline)
	}
}
