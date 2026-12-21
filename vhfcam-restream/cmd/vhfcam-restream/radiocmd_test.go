// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

// A ConnectRetry client that is still in its first connect attempt must not
// park the caller: paho returns a QoS-0 token that never completes there.
func TestPublishRadioCmdDoesNotHangWhileConnecting(t *testing.T) {
	opts := pahomqtt.NewClientOptions().
		AddBroker("tcp://127.0.0.1:1"). // nothing listens here
		SetClientID("vhfcam-radiocmd-test").
		SetConnectRetry(true).
		SetConnectRetryInterval(time.Hour).
		SetConnectTimeout(time.Second)
	c := pahomqtt.NewClient(opts)
	_ = c.Connect() // stays in "connecting" with ConnectRetry
	defer c.Disconnect(0)

	done := make(chan error, 1)
	go func() {
		done <- publishRadioCmd(c, "muehle/uhf/radio/cmd", `{"action":"audio_off","value":"off"}`, 200*time.Millisecond)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("publish to an unconnected client reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("publishRadioCmd hung on a client that is still connecting")
	}
}

func TestPublishRadioCmdNilClient(t *testing.T) {
	if err := publishRadioCmd(nil, "t", "p", time.Second); !errors.Is(err, errMQTTNotConnected) {
		t.Fatalf("err = %v, want errMQTTNotConnected", err)
	}
}

func TestRadioCmdPayload(t *testing.T) {
	for _, a := range []string{"audio_on", "audio_off", "power_on"} {
		if _, err := radioCmdPayload(a); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	if _, err := radioCmdPayload("bogus"); err == nil {
		t.Error("unknown action accepted")
	}
}
