package mqtt

import (
	"strings"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

// stuckToken never completes (no PUBACK).
type stuckToken struct{ pahomqtt.Token }

func (stuckToken) WaitTimeout(time.Duration) bool { return false }
func (stuckToken) Error() error                   { return nil }

type stuckClient struct{ pahomqtt.Client }

func (stuckClient) Publish(string, byte, bool, interface{}) pahomqtt.Token { return stuckToken{} }

// A publish without a PUBACK is reported as unconfirmed, not as failed: paho
// keeps the packet and may deliver it after a reconnect, after the sequence
// already faulted. The fault text must say so.
func TestPublishTimeoutIsUnconfirmed(t *testing.T) {
	old := publishTimeout
	publishTimeout = time.Millisecond
	defer func() { publishTimeout = old }()

	p := &Publisher{}
	p.setClient(stuckClient{})
	err := p.Publish("muehle/power/antennas/cmd", true, []byte(`{"action":"set_power","value":"on"}`))
	if err == nil {
		t.Fatal("Publish without PUBACK returned nil")
	}
	for _, want := range []string{"unconfirmed", "may still be delivered"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
