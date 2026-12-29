package bridge

import (
	"encoding/json"
	"strconv"
	"strings"
)

// PA rule (config power_limit.pa_operate_w): the ceiling follows the PA mode.
//
//	PA operate  ceiling = pa_operate_w (60 W for the OM2000A+)
//	PA standby  ceiling off (with the native mechanism: max_power_level=100)
//
// With the rule on, the bridge owns the ceiling and set_rf_power_limit is
// refused, so the two writers cannot fight.
//
// The rule fails to the low side. "operate" is applied whatever the liveness
// says. "standby" lifts the ceiling only while the PA bridge (/status) and the
// amplifier link (/state.device_online) are both live: the PA bridge publishes
// mode "standby" as its start value before it has talked to the amplifier.
// Anything else holds the last ceiling.

// paView is the last known state of the hf/pa slot (guarded by Bridge.mu).
type paView struct {
	mode         string
	deviceOnline bool
	bridgeOnline bool
}

// HandlePAState takes a (retained) hf/pa /state payload.
func (b *Bridge) HandlePAState(payload []byte) {
	if len(payload) == 0 {
		return // cleared retained topic: hold
	}
	var s struct {
		Mode         string `json:"mode"`
		DeviceOnline bool   `json:"device_online"`
	}
	if err := json.Unmarshal(payload, &s); err != nil {
		b.log.Warnf("pa state: bad payload, power limit held: %v", err)
		return
	}
	b.mu.Lock()
	b.pa.mode, b.pa.deviceOnline = s.Mode, s.DeviceOnline
	b.mu.Unlock()
	b.applyPARule()
}

// HandlePAStatus takes a (retained) hf/pa /status payload.
func (b *Bridge) HandlePAStatus(payload []byte) {
	online := strings.TrimSpace(string(payload)) == "online"
	b.mu.Lock()
	b.pa.bridgeOnline = online
	b.mu.Unlock()
	b.applyPARule()
}

// applyPARule derives the ceiling from the PA view and applies a change.
func (b *Bridge) applyPARule() {
	if b.cfg.PAOperateLimitW <= 0 {
		return
	}
	b.mu.RLock()
	pa, known, cur := b.pa, b.limitKnown, b.state.rfPowerLimit
	b.mu.RUnlock()

	var next optInt
	switch {
	case pa.mode == "operate":
		next = some(b.cfg.PAOperateLimitW)
	case pa.mode == "standby" && pa.deviceOnline && pa.bridgeOnline:
		// ceiling off
	default:
		return // unknown or stale: hold
	}
	if known && cur == next {
		return
	}
	value := "off"
	if next.ok {
		value = strconv.Itoa(next.v)
	}
	b.log.Infof("pa mode %s: rf power limit %s", pa.mode, value)
	b.setPowerLimit(value)
}
