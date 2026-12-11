package mqtt

import (
	"fmt"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

// Publisher is the MQTT surface a bridge core needs. It is a small interface
// so the core can be unit-tested with a recording fake (package memopub).
type Publisher interface {
	// Publish sends a message. retained=true makes the broker store the last
	// value for late subscribers.
	Publish(topic string, retained bool, payload []byte) error
	// IsConnected reports broker connectivity.
	IsConnected() bool
}

// PahoPublisher adapts a paho client to Publisher. Retained documents (meta,
// state) go at QoS 1 per the station model §8, so a dropped update cannot leave
// a stale snapshot on the broker. Non-retained traffic goes at QoS 0.
//
// With WaitTimeout zero, Publish does not wait on the token: paho queues QoS 1
// messages, and connection errors surface through IsConnected. With WaitTimeout
// set, Publish waits at most that long and returns the token error or a
// timeout error. Use the bounded wait when a single worker must not be parked
// by a broker that accepts the connection but stalls its PUBACKs.
type PahoPublisher struct {
	Client      pahomqtt.Client
	WaitTimeout time.Duration
}

// Publish publishes payload on topic.
func (p *PahoPublisher) Publish(topic string, retained bool, payload []byte) error {
	qos := byte(0)
	if retained {
		qos = 1
	}
	tok := p.Client.Publish(topic, qos, retained, payload)
	if p.WaitTimeout <= 0 {
		return nil
	}
	if !tok.WaitTimeout(p.WaitTimeout) {
		return fmt.Errorf("publish %s: timed out after %s", topic, p.WaitTimeout)
	}
	return tok.Error()
}

// IsConnected reports the paho client's connection state. A nil client is
// not connected.
func (p *PahoPublisher) IsConnected() bool {
	return p.Client != nil && p.Client.IsConnected()
}
