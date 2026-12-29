package bridge

import (
	"reflect"
	"testing"
	"time"
)

const (
	paOperate = `{"mode":"operate","device_online":true}`
	paStandby = `{"mode":"standby","device_online":true}`
)

func TestPARule_MaxPowerFollowsPAMode(t *testing.T) {
	b, _, fc := newLimitBridge(t, MechanismNative)
	b.cfg.PAOperateLimitW = 60
	feedTransmit(t, b, "S0|transmit rfpower=36 tunepower=15 max_power_level=100")
	t0 := time.Now()

	b.HandlePAStatus([]byte("online"))
	b.HandlePAState([]byte(paOperate))
	b.enforceLimit(t0)
	feedTransmit(t, b, "S0|transmit max_power_level=60")
	b.HandlePAState([]byte(paStandby))
	b.enforceLimit(t0.Add(2 * time.Second))
	feedTransmit(t, b, "S0|transmit max_power_level=100")
	b.enforceLimit(t0.Add(4 * time.Second))

	// Only the radio-side maximum moves; the RF and TUNE power stay alone.
	want := []txCmd{{knobMax, 60}, {knobMax, 100}}
	if got := fc.txCmds(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
}

func TestPARule_Liveness(t *testing.T) {
	none, sixty := optInt{}, some(60)
	tests := []struct {
		name      string
		status    string
		states    []string
		wantKnown bool
		want      optInt
	}{
		{"operate", "online", []string{paOperate}, true, sixty},
		{"standby", "online", []string{paStandby}, true, none},
		{"operate with the PA bridge offline still limits", "offline", []string{paOperate}, true, sixty},
		{"start value standby, amplifier not reached", "online", []string{`{"mode":"standby","device_online":false}`}, false, none},
		{"standby from a dead PA bridge", "offline", []string{paStandby}, false, none},
		{"amplifier link lost in operate holds", "online", []string{paOperate, `{"mode":"standby","device_online":false}`}, true, sixty},
		{"empty and bad payloads hold", "online", []string{paOperate, "", "{", `{}`}, true, sixty},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, _, _ := newLimitBridge(t, MechanismNative)
			b.cfg.PAOperateLimitW = 60
			b.HandlePAStatus([]byte(tc.status))
			for _, s := range tc.states {
				b.HandlePAState([]byte(s))
			}
			if b.limitKnown != tc.wantKnown || b.state.rfPowerLimit != tc.want {
				t.Errorf("limit known=%v %v, want known=%v %v", b.limitKnown, b.state.rfPowerLimit, tc.wantKnown, tc.want)
			}
		})
	}
}

func TestPARule_StatusAfterStateLifts(t *testing.T) {
	b, _, _ := newLimitBridge(t, MechanismNative)
	b.cfg.PAOperateLimitW = 60
	b.HandlePAState([]byte(paStandby)) // retained delivery order is not fixed
	b.HandlePAStatus([]byte("online"))
	if !b.limitKnown || b.state.rfPowerLimit.ok {
		t.Errorf("limit known=%v %v, want known and off", b.limitKnown, b.state.rfPowerLimit)
	}
}

func TestPARule_OwnsTheCeiling(t *testing.T) {
	b, _, _ := newLimitBridge(t, MechanismNative)
	b.cfg.PAOperateLimitW = 60
	b.HandlePAState([]byte(paOperate))
	b.HandleCommand(cmdJSON("set_rf_power_limit", "off"))
	if b.state.rfPowerLimit != some(60) {
		t.Errorf("set_rf_power_limit changed the ceiling to %v with the PA rule on", b.state.rfPowerLimit)
	}
}

func TestPARule_OffByDefault(t *testing.T) {
	b, _, _ := newLimitBridge(t, MechanismNative)
	b.HandlePAStatus([]byte("online"))
	b.HandlePAState([]byte(paOperate))
	if b.limitKnown {
		t.Error("PA mode set a ceiling with pa_operate_w = 0")
	}
}
