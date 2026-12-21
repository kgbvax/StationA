package main

import (
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

// subClient is a paho client that only counts its subscriptions.
type subClient struct {
	pahomqtt.Client
	mu     sync.Mutex
	topics []string
}

func (c *subClient) Subscribe(topic string, _ byte, _ pahomqtt.MessageHandler) pahomqtt.Token {
	c.mu.Lock()
	c.topics = append(c.topics, topic)
	c.mu.Unlock()
	return &pahomqtt.DummyToken{}
}

func (c *subClient) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.topics)
}

// TestBusOptionsResubscribeAfterReconnect checks that the clean-session client of
// run and test renews its subscriptions on a reconnect.
func TestBusOptionsResubscribeAfterReconnect(t *testing.T) {
	opts, pah := busOptions("tcp://127.0.0.1:1", "id", "", "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !opts.CleanSession || !opts.AutoReconnect {
		t.Fatalf("clean=%v auto=%v", opts.CleanSession, opts.AutoReconnect)
	}
	if opts.OnConnect == nil {
		t.Fatal("no on-connect handler: subscriptions are lost after a reconnect")
	}
	c := &subClient{}
	pah.C = c
	opts.OnConnect(c) // first connect
	if err := pah.Subscribe("muehle/hf/ant-switch/state", func(string, []byte, bool) {}); err != nil {
		t.Fatal(err)
	}
	opts.OnConnect(c) // reconnect
	deadline := time.Now().Add(2 * time.Second)
	for c.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := c.count(); n != 2 {
		t.Fatalf("subscriptions after reconnect: %d, want 2", n)
	}
}
