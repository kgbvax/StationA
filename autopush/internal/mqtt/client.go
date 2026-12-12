// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mqtt wires the engine to the station bus. Every input (paho
// message, token upload, tick) is Enqueued onto one jobs channel and run on
// a single worker, so the engine is single-threaded and no paho handler ever
// publishes. This layer is deliberately thin.
package mqtt

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	sharedmqtt "codeberg.org/kgbvax/stationa/shared/mqtt"
	schema "codeberg.org/kgbvax/stationa/shared/schema"

	"autopush/internal/config"
)

// publishTimeout bounds a Publish Wait so a broker outage cannot wedge the
// jobs worker.
const publishTimeout = 10 * time.Second

// tickInterval drives Handler.Tick (pacing, offline timeout, keepalive).
const tickInterval = time.Second

// Handler is what the jobs worker drives. Every method runs on the worker.
type Handler interface {
	SetConnected(up bool)
	AutoOpStatus(payload []byte)
	AutoOpState(payload []byte)
	AutoOpBeat(payload []byte)
	Tick()
	// Republish publishes /meta and the own /state after a (re)connect.
	Republish()
}

// Publisher is the publish side the handler gets.
type Publisher interface {
	Publish(topic string, qos byte, retained bool, payload []byte) error
}

// publisher adapts paho to Publisher. The client is set after construction
// and on every reconnect, so it sits behind a lock.
type publisher struct {
	mu sync.RWMutex
	cl paho.Client
}

func (p *publisher) set(c paho.Client) { p.mu.Lock(); p.cl = c; p.mu.Unlock() }

// Publish fails fast while the link is down instead of letting paho queue
// the message.
func (p *publisher) Publish(topic string, qos byte, retained bool, payload []byte) error {
	p.mu.RLock()
	cl := p.cl
	p.mu.RUnlock()
	if cl == nil || !cl.IsConnectionOpen() {
		return fmt.Errorf("publish %s: mqtt link down", topic)
	}
	tok := cl.Publish(topic, qos, retained, payload)
	if !tok.WaitTimeout(publishTimeout) {
		return fmt.Errorf("publish %s: timed out after %s", topic, publishTimeout)
	}
	return tok.Error()
}

// Client owns the paho connection and the jobs worker.
type Client struct {
	client paho.Client
	pub    *publisher
	h      Handler
	cfg    config.Config
	log    *slog.Logger
	jobs   chan func()

	tickQueued atomic.Bool
}

// New builds the handler with the publisher and starts the jobs worker and
// the tick. It does not touch the network.
func New(ctx context.Context, cfg config.Config, newHandler func(Publisher) Handler, log *slog.Logger) *Client {
	pub := &publisher{}
	c := &Client{pub: pub, h: newHandler(pub), cfg: cfg, log: log, jobs: make(chan func(), 256)}
	go sharedmqtt.RunJobs(ctx, c.jobs)
	go func() {
		t := time.NewTicker(tickInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				// Coalesced: at most one Tick waits in the queue.
				if c.tickQueued.CompareAndSwap(false, true) {
					sharedmqtt.Enqueue(c.jobs, func() {
						c.tickQueued.Store(false)
						c.h.Tick()
					})
				}
			}
		}
	}()
	return c
}

// Do runs f on the jobs worker (token uploads, APNs results).
func (c *Client) Do(f func()) { sharedmqtt.Enqueue(c.jobs, f) }

// Connect connects to the broker (ctx-aware). With ConnectRetry it blocks
// until the broker accepts; a Warn every 30 s makes that visible.
func (c *Client) Connect(ctx context.Context) error {
	log, m := c.log, c.cfg.MQTT
	client := paho.NewClient(c.buildOptions())
	c.client = client
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				log.Warn("still connecting to the MQTT broker", "broker", m.Broker)
			}
		}
	}()
	log.Info("connecting to the MQTT broker", "broker", m.Broker)
	if err := sharedmqtt.Connect(ctx, client); err != nil {
		return fmt.Errorf("mqtt connect: %w", err)
	}
	c.pub.set(client)
	return nil
}

// buildOptions is the paho configuration (separate so a test pins it).
func (c *Client) buildOptions() *paho.ClientOptions {
	log, pub, h, m := c.log, c.pub, c.h, c.cfg.MQTT
	opts := paho.NewClientOptions()
	opts.AddBroker(m.Broker)
	clientID := m.ClientID
	if clientID == "" {
		clientID = m.Site + "-" + m.Station + "-" + m.Slot
	}
	opts.SetClientID(clientID)
	if m.User != "" {
		opts.SetUsername(m.User)
	}
	if m.Password != "" {
		opts.SetPassword(m.Password)
	}
	opts.SetAutoReconnect(true)
	opts.SetConnectRetry(true)
	// Clean session: every input is a retained snapshot or a live beat;
	// nothing queued while we were away is worth replaying.
	opts.SetCleanSession(true)
	statusTopic := schema.StatusTopic(m.Site, m.Station, m.Slot)
	opts.SetWill(statusTopic, "offline", 1, true)

	opts.OnConnect = func(cl paho.Client) {
		log.Info("MQTT (re)connected", "broker", m.Broker)
		cl.Publish(statusTopic, 1, true, []byte("online")) // fire-and-forget: OnConnect must not block on it
		pub.set(cl)
		sharedmqtt.Enqueue(c.jobs, func() { h.SetConnected(true) })
		c.subscribeAll(cl)
		sharedmqtt.Enqueue(c.jobs, h.Republish)
	}
	opts.OnConnectionLost = func(_ paho.Client, err error) {
		log.Warn("MQTT connection lost", "err", err)
		sharedmqtt.Enqueue(c.jobs, func() { h.SetConnected(false) })
	}
	return opts
}

// Close publishes offline and disconnects.
func (c *Client) Close() {
	if c == nil || c.client == nil {
		return
	}
	m := c.cfg.MQTT
	sharedmqtt.DisconnectOffline(c.client, schema.StatusTopic(m.Site, m.Station, m.Slot), 250)
}

// on returns a paho handler that hands a copy of the payload to f on the
// jobs worker. Handlers never publish.
func (c *Client) on(f func([]byte)) paho.MessageHandler {
	return func(_ paho.Client, msg paho.Message) {
		p := append([]byte(nil), msg.Payload()...)
		sharedmqtt.Enqueue(c.jobs, func() { f(p) })
	}
}

// Sub is one subscription.
type Sub struct {
	Topic string
	QoS   byte
	F     func([]byte)
}

// Topics lists every subscription in order (status first, so a retained
// offline is known before the retained /state), so a test can pin it.
func (c *Client) Topics() []Sub {
	m, h := c.cfg.MQTT, c.h
	st, sl := config.SplitSlot(c.cfg.Source.AutoOp)
	return []Sub{
		{schema.SiblingTopic(m.Site, st, sl, "status"), 1, h.AutoOpStatus},
		{schema.SiblingTopic(m.Site, st, sl, "state"), 1, h.AutoOpState},
		{schema.SiblingTopic(m.Site, st, sl, "beat"), 1, h.AutoOpBeat},
	}
}

func (c *Client) subscribeAll(cl paho.Client) {
	for _, s := range c.Topics() {
		// Bounded Wait: a stalled SUBACK must not park OnConnect silently.
		if tok := cl.Subscribe(s.Topic, s.QoS, c.on(s.F)); !tok.WaitTimeout(publishTimeout) || tok.Error() != nil {
			c.log.Warn("subscribe failed", "topic", s.Topic, "err", tok.Error())
			continue
		}
		c.log.Debug("subscribed", "topic", s.Topic, "qos", s.QoS)
	}
}
