// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
)

// radioCmdTimeout bounds the wait for a radio /cmd publish.
const radioCmdTimeout = 5 * time.Second

// errMQTTNotConnected is returned when the radio /cmd cannot go out because
// the overlay's MQTT client has no open broker connection.
var errMQTTNotConnected = errors.New("mqtt not connected")

// radioCmdPayload returns the /cmd JSON for a radio action.
func radioCmdPayload(action string) (string, error) {
	switch action {
	case "audio_on":
		return `{"action":"audio_on","value":"on"}`, nil
	case "audio_off":
		return `{"action":"audio_off","value":"off"}`, nil
	case "power_on":
		return `{"action":"power_on","value":"on"}`, nil
	}
	return "", fmt.Errorf("unknown radio action %q", action)
}

// publishRadioCmd publishes payload at QoS 0 on topic and waits at most
// timeout. The overlay client uses ConnectRetry, and paho returns a QoS-0
// token that never completes while that client is still in its first connect
// attempt. An unbounded Wait there parked the heartbeat goroutine for good,
// so the 20 s audio_on heartbeat never ran again. So this skips the publish
// while the connection is not open, and bounds the wait for the rare race
// where the connection drops between the check and the publish.
func publishRadioCmd(c pahomqtt.Client, topic, payload string, timeout time.Duration) error {
	if c == nil || !c.IsConnectionOpen() {
		return errMQTTNotConnected
	}
	p := sharedmqtt.PahoPublisher{Client: c, WaitTimeout: timeout}
	return p.Publish(topic, false, []byte(payload))
}
