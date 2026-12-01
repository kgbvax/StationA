package autoop

import (
	"context"
	"fmt"
	"sync"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

// Transport is the part of the bus that antcompare uses. Handlers run on the
// transport's goroutine and must never publish.
type Transport interface {
	// Publish sends a non-retained QoS 1 message and waits for the ack.
	Publish(ctx context.Context, topic string, payload []byte) error
	// Subscribe delivers every message of the topic to h, the retained one first.
	Subscribe(topic string, h func(topic string, payload []byte, retained bool)) error
	// Connected reports whether the broker link is up.
	Connected() bool
}

// Paho adapts a paho client to Transport. It remembers its subscriptions and
// renews them after a reconnect (set OnConnect as the client's on-connect handler):
// a clean session loses them when the link drops.
type Paho struct {
	C pahomqtt.Client

	mu   sync.Mutex
	subs []pahoSub
	once bool
}

type pahoSub struct {
	topic string
	h     func(string, []byte, bool)
}

// OnConnect is the on-connect handler of the paho client. It renews the
// subscriptions on every connect after the first.
func (p *Paho) OnConnect(pahomqtt.Client) {
	p.mu.Lock()
	first := !p.once
	p.once = true
	subs := append([]pahoSub(nil), p.subs...)
	p.mu.Unlock()
	if first {
		return
	}
	go func() {
		for _, s := range subs {
			_ = p.subscribe(s.topic, s.h)
		}
	}()
}

const pahoWait = 10 * time.Second

// Publish implements Transport.
func (p *Paho) Publish(ctx context.Context, topic string, payload []byte) error {
	tok := p.C.Publish(topic, 1, false, payload)
	done := make(chan struct{})
	go func() { tok.Wait(); close(done) }()
	select {
	case <-done:
		return tok.Error()
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pahoWait):
		return fmt.Errorf("publish %s: no ack in %s", topic, pahoWait)
	}
}

// Subscribe implements Transport.
func (p *Paho) Subscribe(topic string, h func(string, []byte, bool)) error {
	p.mu.Lock()
	p.subs = append(p.subs, pahoSub{topic, h})
	p.mu.Unlock()
	return p.subscribe(topic, h)
}

func (p *Paho) subscribe(topic string, h func(string, []byte, bool)) error {
	tok := p.C.Subscribe(topic, 1, func(_ pahomqtt.Client, m pahomqtt.Message) {
		h(m.Topic(), append([]byte(nil), m.Payload()...), m.Retained())
	})
	if !tok.WaitTimeout(pahoWait) {
		return fmt.Errorf("subscribe %s: timeout", topic)
	}
	return tok.Error()
}

// Connected implements Transport.
func (p *Paho) Connected() bool { return p.C.IsConnectionOpen() }
